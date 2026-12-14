package service

// 本文件覆盖 WS3-3a 的会话生命周期：
//   - CreateSDWANSession / RenewSDWANSession 由节点 Agent 调用，节点只能为自己
//     创建/续期会话，且必须已绑定到目标虚拟网络；
//   - ExpireSDWANSessions / ReclaimSDWANSessions 供周期任务调用，先过期再在
//     存活宽限期（survival_sec）之后回收虚拟 IP；
//   - KickSDWANSession 由管理端强制下线，立即吊销并释放地址。
//
// 每次状态迁移都会尽力追加一条 Stage="session" 的链式审计记录；审计写入失败
// 不回滚业务状态（会话可用性优先），但错误不会被静默放大成假成功：业务结果
// 以会话表为准，审计链校验可以独立发现缺口。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

const (
	sdwanSessionDefaultTTL      = 3600
	sdwanSessionMinTTL          = 60
	sdwanSessionMaxTTL          = 7 * 24 * 3600
	sdwanSessionDefaultSurvival = 300
	sdwanSessionMaxSurvival     = 86400
	sdwanSessionMaxConfig       = 64 << 10

	sdwanSessionStatusActive    = "active"
	sdwanSessionStatusExpired   = "expired"
	sdwanSessionStatusReclaimed = "reclaimed"
	sdwanSessionStatusRevoked   = "revoked"

	// sdwanSessionReclaimBatch 单次回收扫描的批大小。
	sdwanSessionReclaimBatch = 500
)

// SDWANSessionQuery 管理端会话查询参数。
type SDWANSessionQuery struct {
	NodeID    uint64 `form:"nodeId"`
	NetworkID uint64 `form:"networkId"`
	UserID    uint64 `form:"userId"`
	Status    string `form:"status"`
	Page      int    `form:"page"`
	PageSize  int    `form:"pageSize"`
}

// CreateSDWANSession 为当前 Agent 节点创建访问会话。
func (s *Service) CreateSDWANSession(ctx context.Context, req *SDWANSessionCreateReq, info *principal.AgentInfo) (*entity.SDWANSession, error) {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	if req.NetworkID == 0 {
		return nil, errs.Invalid("缺少虚拟网络 ID")
	}
	if len(req.Name) > 128 {
		return nil, errs.Invalid("会话名称不能超过 128 字符")
	}
	if len(req.Config) > sdwanSessionMaxConfig {
		return nil, errs.Invalid("会话配置超过 64 KiB")
	}
	ttl, err := normalizeSDWANSessionTTL(req.TTLSeconds)
	if err != nil {
		return nil, err
	}
	survival, err := normalizeSDWANSessionSurvival(req.SurvivalSec)
	if err != nil {
		return nil, err
	}

	// 节点必须已绑定该网络；未显式指定子网时沿用绑定记录上的子网。
	var binding entity.SDWANNodeNetwork
	err = s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND network_id = ?", info.TenantID, info.NodeID, req.NetworkID).
		Take(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrNodeNetworkNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	subnetID := req.SubnetID
	if subnetID == 0 {
		subnetID = binding.SubnetID
	}
	if subnetID > 0 {
		if _, err := s.loadSDWANSubnet(ctx, info.TenantID, req.NetworkID, subnetID); err != nil {
			return nil, err
		}
	}

	virtualIP := ""
	allocated := false
	if subnetID > 0 {
		if s.IPAM == nil {
			return nil, sdwanRuntimeErr("IPAM")
		}
		ip, err := s.IPAM.Allocate(ctx, info.TenantID, req.NetworkID, subnetID, info.NodeID)
		if err != nil {
			return nil, err
		}
		virtualIP = ip
		allocated = true
	}

	now := time.Now().UTC()
	row := &entity.SDWANSession{
		Base: entity.Base{
			ID:         id.Next(),
			CreateTime: now,
			UpdateTime: &now,
		},
		TenantID:    info.TenantID,
		Name:        strings.TrimSpace(req.Name),
		UserID:      req.UserID,
		NodeID:      info.NodeID,
		NetworkID:   req.NetworkID,
		SubnetID:    subnetID,
		VirtualIP:   virtualIP,
		SessionKey:  newSDWANSessionKey(),
		SurvivalSec: survival,
		StartedAt:   now,
		ExpiresAt:   now.Add(time.Duration(ttl) * time.Second),
		Status:      sdwanSessionStatusActive,
		IsolationOk: allocated,
		Config:      req.Config,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		if allocated {
			// 会话没有落库，地址不应被占用；释放失败由 IPAM 的过期回收兜底。
			_ = s.IPAM.Release(ctx, subnetID, info.NodeID)
		}
		return nil, errs.ErrDB.WithErr(err)
	}

	s.traceSDWANSession(ctx, row, "allow", "会话创建")
	return row, nil
}

// RenewSDWANSession 为当前 Agent 节点续期会话。
//
// 只有 active 且尚未到期的会话可以续期；已过期的会话在此处顺带标记为
// expired，续期方拿到 70502，下一次回收任务会释放地址。
func (s *Service) RenewSDWANSession(ctx context.Context, req *SDWANSessionRenewReq, info *principal.AgentInfo) (*entity.SDWANSession, error) {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	key := strings.TrimSpace(req.SessionKey)
	if key == "" {
		return nil, errs.Invalid("缺少会话密钥")
	}

	var sess entity.SDWANSession
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND session_key = ?", info.TenantID, info.NodeID, key).
		Take(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrSessionNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	now := time.Now().UTC()
	if sess.Status != sdwanSessionStatusActive {
		return nil, errs.ErrSessionNotFound
	}
	if !sess.ExpiresAt.After(now) {
		res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSession{}).
			Where("id = ? AND status = ?", sess.ID, sdwanSessionStatusActive).
			Updates(map[string]any{
				"status":      sdwanSessionStatusExpired,
				"update_time": now,
			})
		if res.Error != nil {
			return nil, errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected > 0 {
			// 只在本次真正完成状态迁移时写审计，避免并发续期/过期任务
			// 重复记录同一迁移。
			sess.Status = sdwanSessionStatusExpired
			sess.UpdateTime = &now
			s.traceSDWANSession(ctx, &sess, "drop", "续期时发现会话已过期")
		}
		return nil, errs.ErrSessionExpired
	}

	ttl, err := s.sdwanRenewTTL(&sess, req.TTLSeconds)
	if err != nil {
		return nil, err
	}
	newExpiry := now.Add(time.Duration(ttl) * time.Second)
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSession{}).
		Where("id = ? AND status = ? AND expires_at > ?", sess.ID, sdwanSessionStatusActive, now).
		Updates(map[string]any{
			"expires_at":  newExpiry,
			"renewed_at":  now,
			"update_time": now,
		})
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		// 并发过期/踢下线：以当前状态为准返回过期。
		return nil, errs.ErrSessionExpired
	}
	sess.ExpiresAt = newExpiry
	sess.RenewedAt = &now
	sess.UpdateTime = &now

	s.traceSDWANSession(ctx, &sess, "allow", "会话续期")
	return &sess, nil
}

// ExpireSDWANSessions 把已到期的 active 会话标记为 expired。
//
// tenantID 为 0 时处理全部租户（周期任务），否则只处理指定租户。
// 按 id 游标分批读回会话并逐条条件更新：只有真正完成迁移的记录才写审计，
// 并发反复调用不会产生重复的过期事件。
func (s *Service) ExpireSDWANSessions(ctx context.Context, tenantID uint64) (int64, error) {
	now := time.Now().UTC()
	var expired int64
	var lastID uint64
	for {
		batch := make([]entity.SDWANSession, 0, sdwanSessionReclaimBatch)
		query := s.Repo.DB.WithContext(ctx).
			Where("status = ? AND expires_at <= ?", sdwanSessionStatusActive, now)
		if tenantID > 0 {
			query = query.Where("tenant_id = ?", tenantID)
		}
		if lastID > 0 {
			query = query.Where("id > ?", lastID)
		}
		if err := query.Order("id ASC").Limit(sdwanSessionReclaimBatch).Find(&batch).Error; err != nil {
			return expired, errs.ErrDB.WithErr(err)
		}
		if len(batch) == 0 {
			break
		}
		for i := range batch {
			sess := &batch[i]
			res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSession{}).
				Where("id = ? AND status = ?", sess.ID, sdwanSessionStatusActive).
				Updates(map[string]any{
					"status":      sdwanSessionStatusExpired,
					"update_time": now,
				})
			if res.Error != nil {
				return expired, errs.ErrDB.WithErr(res.Error)
			}
			if res.RowsAffected == 0 {
				continue
			}
			expired += res.RowsAffected
			sess.Status = sdwanSessionStatusExpired
			sess.UpdateTime = &now
			s.traceSDWANSession(ctx, sess, "drop", "会话过期")
		}
		lastID = batch[len(batch)-1].ID
		if len(batch) < sdwanSessionReclaimBatch {
			break
		}
	}
	return expired, nil
}

// ReclaimSDWANSessions 回收超过存活宽限期的过期会话并释放虚拟 IP。
//
// 回收条件为 expires_at + survival_sec <= now；tenantID 为 0 时处理全部租户。
func (s *Service) ReclaimSDWANSessions(ctx context.Context, tenantID uint64) (int64, error) {
	if s.IPAM == nil {
		return 0, sdwanRuntimeErr("IPAM")
	}
	now := time.Now().UTC()
	var reclaimed int64
	var firstErr error
	// 按 (expires_at, id) 游标推进：即使整批都还没过存活宽限期，游标也会
	// 前进，不会像无游标分页那样原地重复拉取同一批记录。
	var lastExpiry time.Time
	var lastID uint64

	for {
		batch := make([]entity.SDWANSession, 0, sdwanSessionReclaimBatch)
		query := s.Repo.DB.WithContext(ctx).
			Where("status = ? AND expires_at <= ?", sdwanSessionStatusExpired, now)
		if tenantID > 0 {
			query = query.Where("tenant_id = ?", tenantID)
		}
		if !lastExpiry.IsZero() {
			query = query.Where("(expires_at > ? OR (expires_at = ? AND id > ?))", lastExpiry, lastExpiry, lastID)
		}
		if err := query.Order("expires_at ASC, id ASC").Limit(sdwanSessionReclaimBatch).Find(&batch).Error; err != nil {
			return reclaimed, errs.ErrDB.WithErr(err)
		}
		if len(batch) == 0 {
			break
		}
		for i := range batch {
			sess := &batch[i]
			graceEnd := sess.ExpiresAt.Add(time.Duration(sess.SurvivalSec) * time.Second)
			if graceEnd.After(now) {
				continue
			}
			if sess.SubnetID > 0 {
				if err := s.IPAM.Release(ctx, sess.SubnetID, sess.NodeID); err != nil {
					// 地址没释放成功就不标记 reclaimed，下一轮继续重试；
					// 单条失败不阻塞同批其他会话的回收。
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
			}
			res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSession{}).
				Where("id = ? AND status = ?", sess.ID, sdwanSessionStatusExpired).
				Updates(map[string]any{
					"status":       sdwanSessionStatusReclaimed,
					"reclaimed_at": now,
					"update_time":  now,
				})
			if res.Error != nil {
				return reclaimed, errs.ErrDB.WithErr(res.Error)
			}
			reclaimed += res.RowsAffected
			if res.RowsAffected > 0 {
				sess.Status = sdwanSessionStatusReclaimed
				sess.UpdateTime = &now
				s.traceSDWANSession(ctx, sess, "drop", "会话回收（超过存活宽限期）")
			}
		}
		lastRow := &batch[len(batch)-1]
		lastExpiry = lastRow.ExpiresAt
		lastID = lastRow.ID
		if len(batch) < sdwanSessionReclaimBatch {
			break
		}
	}
	return reclaimed, firstErr
}

// KickSDWANSession 管理端强制下线会话，立即吊销并释放地址。
func (s *Service) KickSDWANSession(ctx context.Context, sessionID uint64, p *principal.Info) (*entity.SDWANSession, error) {
	if sessionID == 0 {
		return nil, errs.Invalid("缺少会话 ID")
	}
	tenantID := sdwanTenantID(p)

	var sess entity.SDWANSession
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", tenantID, sessionID).
		Take(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrSessionNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if sess.Status != sdwanSessionStatusActive && sess.Status != sdwanSessionStatusExpired {
		return nil, errs.ErrInvalidStatus
	}

	if sess.SubnetID > 0 {
		if s.IPAM == nil {
			return nil, sdwanRuntimeErr("IPAM")
		}
		if err := s.IPAM.Release(ctx, sess.SubnetID, sess.NodeID); err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSession{}).
		Where("id = ? AND status IN ?", sess.ID, []string{sdwanSessionStatusActive, sdwanSessionStatusExpired}).
		Updates(map[string]any{
			"status":       sdwanSessionStatusRevoked,
			"reclaimed_at": now,
			"update_time":  now,
			"update_by":    sdwanUserID(p),
		})
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrInvalidStatus
	}
	sess.Status = sdwanSessionStatusRevoked
	sess.ReclaimedAt = &now
	sess.UpdateTime = &now

	s.traceSDWANSession(ctx, &sess, "deny",
		"会话被强制下线；操作人="+strconv.FormatUint(sdwanUserID(p), 10))
	return &sess, nil
}

// GetSDWANSession 按 ID 查询本租户会话。
func (s *Service) GetSDWANSession(ctx context.Context, sessionID uint64, p *principal.Info) (*entity.SDWANSession, error) {
	if sessionID == 0 {
		return nil, errs.Invalid("缺少会话 ID")
	}
	var sess entity.SDWANSession
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", sdwanTenantID(p), sessionID).
		Take(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrSessionNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &sess, nil
}

// ListSDWANSessions 分页查询本租户会话。
func (s *Service) ListSDWANSessions(ctx context.Context, q *SDWANSessionQuery, p *principal.Info) ([]entity.SDWANSession, int64, error) {
	if q == nil {
		q = &SDWANSessionQuery{}
	}
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)

	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSession{}).Where("tenant_id = ?", tenantID)
	if q.NodeID > 0 {
		query = query.Where("node_id = ?", q.NodeID)
	}
	if q.NetworkID > 0 {
		query = query.Where("network_id = ?", q.NetworkID)
	}
	if q.UserID > 0 {
		query = query.Where("user_id = ?", q.UserID)
	}
	if status := strings.TrimSpace(q.Status); status != "" && status != "all" {
		query = query.Where("status = ?", status)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANSession, 0, pageSize)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// ---------------------------------------------------------------------------
// 内部辅助
// ---------------------------------------------------------------------------

func normalizeSDWANSessionTTL(v int) (int, error) {
	if v == 0 {
		return sdwanSessionDefaultTTL, nil
	}
	if v < sdwanSessionMinTTL || v > sdwanSessionMaxTTL {
		return 0, errs.Invalid("会话有效期必须在 60 秒到 7 天之间")
	}
	return v, nil
}

func normalizeSDWANSessionSurvival(v int) (int, error) {
	if v == 0 {
		return sdwanSessionDefaultSurvival, nil
	}
	if v < 0 || v > sdwanSessionMaxSurvival {
		return 0, errs.Invalid("会话存活宽限期必须在 0 到 86400 秒之间")
	}
	return v, nil
}

// sdwanRenewTTL 续期有效期：显式指定则校验，否则沿用原会话的 TTL。
func (s *Service) sdwanRenewTTL(sess *entity.SDWANSession, requested int) (int, error) {
	if requested > 0 {
		return normalizeSDWANSessionTTL(requested)
	}
	ttl := int(sess.ExpiresAt.Sub(sess.StartedAt) / time.Second)
	if ttl < sdwanSessionMinTTL {
		ttl = sdwanSessionMinTTL
	}
	if ttl > sdwanSessionMaxTTL {
		ttl = sdwanSessionMaxTTL
	}
	return ttl, nil
}

func newSDWANSessionKey() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf[:])
}

// traceSDWANSession 尽力追加会话审计记录，TraceID 使用会话 ID。
//
// LinkParent 让同一会话的多次状态迁移（创建 → 续期 → 过期 → 回收 → 强制
// 下线）在审计链内串成一条消息链，按 traceId 查询即可按序还原生命周期。
func (s *Service) traceSDWANSession(ctx context.Context, sess *entity.SDWANSession, decision, detail string) {
	if sess == nil || sess.TenantID == 0 {
		return
	}
	subject := strings.TrimSpace(sess.Name)
	if subject == "" {
		subject = "session:" + strconv.FormatUint(sess.ID, 10)
	}
	_, _ = s.AppendSDWANTrace(ctx, &SDWANTraceEntry{
		TenantID:   sess.TenantID,
		TraceID:    strconv.FormatUint(sess.ID, 10),
		LinkParent: true,
		NetworkID:  sess.NetworkID,
		NodeID:     sess.NodeID,
		Stage:      "session",
		Decision:   decision,
		Subject:    subject,
		Detail:     sdwanSessionTraceDetail(detail, sess),
		OccurredAt: time.Now().UTC(),
	})
}

// sdwanSessionTraceDetail 把会话关键状态附到审计明细上，便于仅凭审计链
// 还原迁移发生在什么状态下、到期时间与虚拟 IP 是什么。
func sdwanSessionTraceDetail(detail string, sess *entity.SDWANSession) string {
	if sess == nil {
		return detail
	}
	parts := make([]string, 0, 4)
	if detail != "" {
		parts = append(parts, detail)
	}
	if sess.Status != "" {
		parts = append(parts, "status="+sess.Status)
	}
	if !sess.ExpiresAt.IsZero() {
		parts = append(parts, "expiresAt="+sess.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if ip := strings.TrimSpace(sess.VirtualIP); ip != "" {
		parts = append(parts, "virtualIp="+ip)
	}
	return strings.Join(parts, "；")
}
