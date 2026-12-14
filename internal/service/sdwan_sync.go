package service

// 本文件实现多级控制器之间的策略/拓扑/状态增量同步（指标 7/36）。
//
// 设计：
//   - 每个控制器都可以「推」自己的快照（策略/网络/区域）给配置的 controller_peer；
//   - 快照版本取「被同步对象最近一次更新时间（Unix 毫秒）」，天然单调，与
//     sdwan_controller_peer.last_version 语义一致；
//   - 同步是 best-effort 的异步守护：对等体不可达只记录日志，不影响本地控制面
//     运行（指标 36：分控失联时本地路由/接入互访保持、既有策略继续执行）；
//   - 恢复后下一轮周期同步自动补齐（last_version 落后即推送），无需人工重放；
//   - 接收端用配置里共享的 X-SDwan-Sync-Token 做常量时间比对，未配置令牌时
//     整体拒绝（fail closed，不降级认证）。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/logger"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

const (
	sdwanSyncDefaultInterval = 10 * time.Second
	sdwanSyncHTTPTimeout     = 10 * time.Second
	sdwanSyncTokenHeader     = "X-Sdwan-Sync-Token"
	sdwanSyncPushPath        = "/api/v1/internal/controller-sync/push"
)

// ---------------------------------------------------------------------------
// 载荷结构
// ---------------------------------------------------------------------------

// SDWANSyncPolicy 是策略的同步投影（只含同步需要的字段）。
type SDWANSyncPolicy struct {
	ID         uint64     `json:"id,string"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	SrcDomain  uint64     `json:"srcDomain,string"`
	DstDomain  uint64     `json:"dstDomain,string"`
	SrcCIDR    string     `json:"srcCidr"`
	DstCIDR    string     `json:"dstCidr"`
	Protocol   string     `json:"protocol"`
	Ports      string     `json:"ports"`
	Action     string     `json:"action"`
	Priority   int        `json:"priority"`
	Subject    string     `json:"subject"`
	NetworkIDs string     `json:"networkIds"`
	Enabled    bool       `json:"enabled"`
	ValidFrom  *time.Time `json:"validFrom,omitempty"`
	ValidTo    *time.Time `json:"validTo,omitempty"`
	Version    int64      `json:"version"`
	Source     string     `json:"source"`
}

// SDWANSyncNetwork 是虚拟网络的同步投影。
type SDWANSyncNetwork struct {
	ID            uint64 `json:"id,string"`
	Name          string `json:"name"`
	Code          string `json:"code"`
	Kind          string `json:"kind"`
	CIDR          string `json:"cidr"`
	DefaultAction string `json:"defaultAction"`
	RelayEnabled  bool   `json:"relayEnabled"`
	Lighthouse    bool   `json:"lighthouse"`
	MTU           int    `json:"mtu"`
	Status        int    `json:"status"`
}

// SDWANSyncRegion 是区域树的同步投影。
type SDWANSyncRegion struct {
	ID        uint64 `json:"id,string"`
	ParentID  uint64 `json:"parentId,string"`
	Name      string `json:"name"`
	Code      string `json:"code"`
	Level     int    `json:"level"`
	PublicURL string `json:"publicUrl"`
	Status    int    `json:"status"`
}

// SDWANSyncSnapshot 一次同步的控制面快照。
type SDWANSyncSnapshot struct {
	TenantID  uint64             `json:"tenantId,string"`
	Revision  int64              `json:"revision"` // 被同步对象最近更新时间（Unix 毫秒）
	Checksum  string             `json:"checksum"` // 载荷规范化摘要，便于对端校验
	Generated time.Time          `json:"generatedAt"`
	Policies  []SDWANSyncPolicy  `json:"policies"`
	Networks  []SDWANSyncNetwork `json:"networks"`
	Regions   []SDWANSyncRegion  `json:"regions"`
}

// SDWANSyncApplyResult 接收端应用结果。
type SDWANSyncApplyResult struct {
	Applied  int   `json:"applied"`
	Revision int64 `json:"revision"`
	Policies int   `json:"policies"`
	Networks int   `json:"networks"`
	Regions  int   `json:"regions"`
}

// ---------------------------------------------------------------------------
// 快照生成
// ---------------------------------------------------------------------------

// BuildSDWANSyncSnapshot 生成租户级同步快照与版本号。
//
// 版本取三类对象最近更新时间（Unix 毫秒）的最大值：内容不变时版本不变，
// 任何写入都会推进版本，从而被对等体识别为「有新数据需要同步」。
func (s *Service) BuildSDWANSyncSnapshot(ctx context.Context, tenantID uint64) (*SDWANSyncSnapshot, error) {
	if tenantID == 0 {
		return nil, errs.Invalid("同步租户不能为空")
	}
	db := s.Repo.DB.WithContext(ctx)

	var err error
	var policies []entity.SDWANPolicy
	if err := db.Where("tenant_id = ?", tenantID).
		Order("id ASC").Find(&policies).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	var networks []entity.SDWANNetwork
	if err := db.Where("tenant_id = ?", tenantID).
		Order("id ASC").Find(&networks).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	var regions []entity.SDWANRegion
	if err := db.Where("tenant_id = ?", tenantID).
		Order("id ASC").Find(&regions).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	snap := &SDWANSyncSnapshot{
		TenantID:  tenantID,
		Generated: time.Now().UTC(),
		Policies:  make([]SDWANSyncPolicy, 0, len(policies)),
		Networks:  make([]SDWANSyncNetwork, 0, len(networks)),
		Regions:   make([]SDWANSyncRegion, 0, len(regions)),
	}
	var latest int64
	for i := range policies {
		p := policies[i]
		if t := policyUpdateMillis(p.ValidTo, p.Base.UpdateTime); t > latest {
			latest = t
		}
		snap.Policies = append(snap.Policies, SDWANSyncPolicy{
			ID: p.ID, Name: p.Name, Kind: p.Kind, SrcDomain: p.SrcDomain, DstDomain: p.DstDomain,
			SrcCIDR: p.SrcCIDR, DstCIDR: p.DstCIDR, Protocol: p.Protocol, Ports: p.Ports,
			Action: p.Action, Priority: p.Priority, Subject: p.Subject, NetworkIDs: p.NetworkIDs,
			Enabled: p.Enabled, ValidFrom: p.ValidFrom, ValidTo: p.ValidTo,
			Version: p.Version, Source: p.Source,
		})
	}
	for i := range networks {
		n := networks[i]
		if t := baseUpdateMillis(n.Base.UpdateTime); t > latest {
			latest = t
		}
		snap.Networks = append(snap.Networks, SDWANSyncNetwork{
			ID: n.ID, Name: n.Name, Code: n.Code, Kind: n.Kind, CIDR: n.CIDR,
			DefaultAction: n.DefaultAction, RelayEnabled: n.RelayEnabled,
			Lighthouse: n.Lighthouse, MTU: n.MTU, Status: n.Status,
		})
	}
	for i := range regions {
		r := regions[i]
		if t := baseUpdateMillis(r.Base.UpdateTime); t > latest {
			latest = t
		}
		snap.Regions = append(snap.Regions, SDWANSyncRegion{
			ID: r.ID, ParentID: r.ParentID, Name: r.Name, Code: r.Code,
			Level: r.Level, PublicURL: r.PublicURL, Status: r.Status,
		})
	}
	snap.Revision = latest
	if snap.Checksum, err = sdwanSyncChecksum(snap); err != nil {
		return nil, errs.ErrInternal.WithErr(err)
	}
	return snap, nil
}

// sdwanSyncChecksum 计算载荷摘要（排除 Generated 与 Checksum 自身）。
func sdwanSyncChecksum(snap *SDWANSyncSnapshot) (string, error) {
	canonical := *snap
	canonical.Checksum = ""
	canonical.Generated = time.Time{}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func baseUpdateMillis(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}

func policyUpdateMillis(validTo *time.Time, update *time.Time) int64 {
	if t := baseUpdateMillis(update); t > 0 {
		return t
	}
	return baseUpdateMillis(validTo)
}

// ------------------------------------------------------------------------------------------------------------------------------------------
// 快照应用（接收端）
// ------------------------------------------------------------------------------------------------------------------------------------------

// ApplySDWANSyncSnapshot 幂等应用对端快照：网络/区域按编码、策略按名称 upsert。
//
// 故意不覆盖本地 ID（各控制器独立雪花 ID），以业务键对齐；应用后刷新策略
// 引擎快照并推进受影响网络的节点配置版本，使数据面防火墙同步更新。
func (s *Service) ApplySDWANSyncSnapshot(ctx context.Context, tenantID uint64, snap *SDWANSyncSnapshot) (*SDWANSyncApplyResult, error) {
	if snap == nil {
		return nil, errs.Invalid("同步快照不能为空")
	}
	if err := sdwanVerifySyncSnapshot(snap); err != nil {
		return nil, err
	}
	res := &SDWANSyncApplyResult{Revision: snap.Revision}

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		// 网络：按 code upsert
		for _, n := range snap.Networks {
			var row entity.SDWANNetwork
			err := tx.Where("tenant_id = ? AND code = ?", tenantID, n.Code).Take(&row).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				row = entity.SDWANNetwork{
					Base:     entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
					TenantID: tenantID,
				}
				row.Name, row.Code, row.Kind, row.CIDR = n.Name, n.Code, n.Kind, n.CIDR
				row.DefaultAction, row.RelayEnabled, row.Lighthouse = n.DefaultAction, n.RelayEnabled, n.Lighthouse
				row.MTU, row.Status = n.MTU, n.Status
				if row.Kind == "" {
					row.Kind = "business"
				}
				if row.DefaultAction == "" {
					row.DefaultAction = "deny"
				}
				if err := tx.Create(&row).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
				res.Networks++
			case err != nil:
				return errs.ErrDB.WithErr(err)
			default:
				updates := map[string]any{
					"name": n.Name, "kind": n.Kind, "cidr": n.CIDR,
					"default_action": n.DefaultAction, "relay_enabled": n.RelayEnabled,
					"lighthouse": n.Lighthouse, "mtu": n.MTU, "status": n.Status,
					"update_time": now,
				}
				if err := tx.Model(&entity.SDWANNetwork{}).
					Where("id = ? AND tenant_id = ?", row.ID, tenantID).
					Updates(updates).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
			}
		}
		// 区域：按 code upsert（父级用编码对齐后的关系由对端保证，分控按自身树维护）。
		for _, r := range snap.Regions {
			var row entity.SDWANRegion
			err := tx.Where("tenant_id = ? AND code = ?", tenantID, r.Code).Take(&row).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				row = entity.SDWANRegion{
					Base:     entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
					TenantID: tenantID,
				}
				row.Name, row.Code, row.Level = r.Name, r.Code, r.Level
				row.PublicURL, row.Status = r.PublicURL, r.Status
				if err := tx.Create(&row).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
				res.Regions++
			case err != nil:
				return errs.ErrDB.WithErr(err)
			default:
				if err := tx.Model(&entity.SDWANRegion{}).
					Where("id = ? AND tenant_id = ?", row.ID, tenantID).
					Updates(map[string]any{
						"name": r.Name, "level": r.Level,
						"public_url": r.PublicURL, "status": r.Status,
						"update_time": now,
					}).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
			}
		}
		// 策略：按 (kind, name) upsert
		for _, p := range snap.Policies {
			var row entity.SDWANPolicy
			err := tx.Where("tenant_id = ? AND kind = ? AND name = ?", tenantID, p.Kind, p.Name).
				Take(&row).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				row = entity.SDWANPolicy{
					Base:     entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
					TenantID: tenantID,
				}
				row.Name, row.Kind, row.SrcDomain, row.DstDomain = p.Name, p.Kind, p.SrcDomain, p.DstDomain
				row.SrcCIDR, row.DstCIDR, row.Protocol, row.Ports = p.SrcCIDR, p.DstCIDR, p.Protocol, p.Ports
				row.Action, row.Priority, row.Subject = p.Action, p.Priority, p.Subject
				row.NetworkIDs, row.Enabled = p.NetworkIDs, p.Enabled
				row.ValidFrom, row.ValidTo = p.ValidFrom, p.ValidTo
				row.Version, row.Source = p.Version, p.Source
				if row.Protocol == "" {
					row.Protocol = "any"
				}
				if row.Action == "" {
					row.Action = policy.ActionDeny
				}
				if err := tx.Create(&row).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
				res.Policies++
			case err != nil:
				return errs.ErrDB.WithErr(err)
			default:
				if err := tx.Model(&entity.SDWANPolicy{}).
					Where("id = ? AND tenant_id = ?", row.ID, tenantID).
					Updates(map[string]any{
						"src_domain": p.SrcDomain, "dst_domain": p.DstDomain,
						"src_cidr": p.SrcCIDR, "dst_cidr": p.DstCIDR,
						"protocol": p.Protocol, "ports": p.Ports, "action": p.Action,
						"priority": p.Priority, "subject": p.Subject,
						"network_ids": p.NetworkIDs, "enabled": p.Enabled,
						"valid_from": p.ValidFrom, "valid_to": p.ValidTo,
						"version": p.Version, "source": p.Source,
						"update_time": now,
					}).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
			}
		}
		res.Applied = res.Policies + res.Networks + res.Regions
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 应用后半：策略快照 + 数据面配置版本推进（数据面防火墙随之更新）。
	s.reloadSDWANPolicy(ctx)
	for _, n := range snap.Networks {
		s.bumpSDWANPolicyConfigVersions(ctx, tenantID, fmt.Sprintf("%d", n.ID))
	}
	return res, nil
}

// sdwanVerifySyncSnapshot 校验载荷完整性（Checksum 必须与内容一致）。
func sdwanVerifySyncSnapshot(snap *SDWANSyncSnapshot) error {
	if snap.TenantID == 0 {
		return errs.Invalid("同步快照缺少租户")
	}
	want := snap.Checksum
	got, err := sdwanSyncChecksum(snap)
	if err != nil {
		return errs.InvalidErr(err)
	}
	if want == "" || subtle.ConstantTimeCompare([]byte(want), []byte(got)) != 1 {
		return errs.Invalid("同步快照校验失败（内容与摘要不一致）")
	}
	return nil
}

// ------------------------------------------------------------------------------------------------------------------------------------------
// 推送（发送端）
// ------------------------------------------------------------------------------------------------------------------------------------------

// sdwanSyncTokenOf 解密对等体同步令牌。
func (s *Service) sdwanSyncTokenOf(peer *entity.SDWANControllerPeer) (string, error) {
	if peer.SyncTokenEnc == "" {
		return strings.TrimSpace(s.Cfg.SDWAN.Controller.SyncToken), nil
	}
	if s.PKIKeyring == nil {
		return "", errs.ErrInternal.WithErr(fmt.Errorf("PKI 密钥环未初始化，无法解密同步令牌"))
	}
	raw, err := s.PKIKeyring.Open(peer.SyncTokenEnc)
	if err != nil {
		return "", errs.ErrInternal.WithErr(err)
	}
	return string(raw), nil
}

// PushSDWANSyncSnapshot 向一个对等体推送快照。
func (s *Service) PushSDWANSyncSnapshot(ctx context.Context, peerURL, token string, snap *SDWANSyncSnapshot) error {
	peerURL = strings.TrimSuffix(strings.TrimSpace(peerURL), "/")
	if peerURL == "" {
		return errs.Invalid("对等体地址为空")
	}
	body, err := json.Marshal(snap)
	if err != nil {
		return errs.InvalidErr(err)
	}
	pctx, cancel := context.WithTimeout(context.Context(ctx), sdwanSyncHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodPost, peerURL+sdwanSyncPushPath, bytes.NewReader(body))
	if err != nil {
		return errs.InvalidErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(sdwanSyncTokenHeader, token)
	client := &http.Client{Timeout: sdwanSyncHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return errs.ErrInternal.WithErr(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errs.ErrInternal.WithErr(fmt.Errorf("对等体返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw))))
	}
	return nil
}

// SyncSDWANControllerPeersOnce 执行一轮对等体同步：版本落后即推送，成功后
// 更新 last_version/last_sync_at。单个对等体失败不影响其它对等体。
func (s *Service) SyncSDWANControllerPeersOnce(ctx context.Context, tenantID uint64) (int, error) {
	if tenantID == 0 {
		return 0, errs.Invalid("同步租户不能为空")
	}
	snap, err := s.BuildSDWANSyncSnapshot(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	if snap.Revision == 0 {
		return 0, nil // 没有可同步对象
	}
	var peers []entity.SDWANControllerPeer
	if err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND status = ?", tenantID, 1).
		Order("id ASC").Find(&peers).Error; err != nil {
		return 0, errs.ErrDB.WithErr(err)
	}
	pushed := 0
	for i := range peers {
		peer := peers[i]
		if peer.LastVersion >= snap.Revision {
			continue // 已同步，无需推送
		}
		token, terr := s.sdwanSyncTokenOf(&peer)
		if terr != nil {
			logger.S().Warnw("SDWAN 同步跳过：无法获取对等体令牌", "peer", peer.Name, "err", terr)
			continue
		}
		if err := s.PushSDWANSyncSnapshot(ctx, peer.URL, token, snap); err != nil {
			logger.S().Warnw("SDWAN 同步推送失败，下一轮重试（本地控制面不受影响）",
				"peer", peer.Name, "url", peer.URL, "revision", snap.Revision, "err", err)
			continue
		}
		now := time.Now().UTC()
		uid := sdwanUserID(nil)
		if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANControllerPeer{}).
			Where("id = ? AND tenant_id = ?", peer.ID, tenantID).
			Updates(map[string]any{
				"last_version": snap.Revision,
				"last_sync_at": now,
				"update_by":    uid,
				"update_time":  now,
			}).Error; err != nil {
			logger.S().Warnw("SDWAN 同步成功后写回版本失败", "peer", peer.Name, "err", err)
			continue
		}
		pushed++
	}
	return pushed, nil
}

// RunSDWANControllerSync 周期同步守护，直到 ctx 取消（指标 7/36）。
func (s *Service) RunSDWANControllerSync(ctx context.Context, tenantID uint64, interval time.Duration) {
	if interval <= 0 {
		interval = sdwanSyncDefaultInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// 仅主控推送同步；备控失去租约后自动停止推送，避免双写（指标 35/36）。
			if !s.IsSDWANLeader() {
				continue
			}
			rctx, cancel := context.WithTimeout(context.Context(ctx), sdwanSyncHTTPTimeout+5*time.Second)
			if _, err := s.SyncSDWANControllerPeersOnce(rctx, tenantID); err != nil {
				logger.S().Warnw("SDWAN 控制器同步失败，下一轮重试", "err", err)
			}
			cancel()
		}
	}
}

// VerifySDWANSyncToken 常量时间比对入站同步令牌。
func VerifySDWANSyncToken(got, want string) bool {
	got, want = strings.TrimSpace(got), strings.TrimSpace(want)
	if got == "" || want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
