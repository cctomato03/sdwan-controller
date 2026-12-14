package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// SDWANMigrationReq 实例业务迁移请求（指标 48）。
//
// 语义：把节点 NodeID 在某虚拟网络中的实例（同虚拟 IP/角色/证书能力）
// 迁移到 ToNodeID。控制面先让目标节点生成实例，再让源节点离网；
// Verify 校验目标节点已回执配置后完成，Rollback 可恢复源节点。
type SDWANMigrationReq struct {
	NetworkID uint64 `json:"networkId,string" binding:"required"`
	NodeID    uint64 `json:"nodeId,string" binding:"required"`
	ToNodeID  uint64 `json:"toNodeId,string" binding:"required"`
	Mode      string `json:"mode"`
}

// CreateSDWANMigration 创建迁移任务并切换到目标节点。
func (s *Service) CreateSDWANMigration(ctx context.Context, req *SDWANMigrationReq, p *principal.Info) (*entity.SDWANMigration, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	if req == nil || req.NetworkID == 0 || req.NodeID == 0 || req.ToNodeID == 0 {
		return nil, errs.Invalid("networkId/nodeId/toNodeId 不能为空")
	}
	if req.NodeID == req.ToNodeID {
		return nil, errs.Invalid("源节点与目标节点不能相同")
	}
	keyring := s.PKIKeyring
	if keyring == nil {
		return nil, sdwanRuntimeErr("PKI 密钥环")
	}
	now := time.Now()
	var out *entity.SDWANMigration
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		network, err := loadSDWANNetworkTx(ctx, tx, tenantID, req.NetworkID)
		if err != nil {
			return err
		}
		srcNode, err := loadSDWANNodeTx(ctx, tx, tenantID, req.NodeID)
		if err != nil {
			return err
		}
		dstNode, err := loadSDWANNodeTx(ctx, tx, tenantID, req.ToNodeID)
		if err != nil {
			return err
		}
		if dstNode.Status == "blocked" || dstNode.Status == "revoked" {
			return errs.Invalid("目标节点不可用（已阻断或吊销）")
		}
		var tokens int64
		if err := tx.Model(&entity.SDWANNodeToken{}).
			Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, dstNode.ID, "active").
			Count(&tokens).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if tokens == 0 {
			return errs.Invalid("目标节点尚未入网（无可用 Agent 令牌），无法接管实例")
		}
		var src entity.SDWANNodeNetwork
		if err := tx.Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, srcNode.ID, network.ID).
			Take(&src).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrNodeNetworkNotFound
			}
			return errs.ErrDB.WithErr(err)
		}
		if src.Status != "active" || strings.TrimSpace(src.VirtualIP) == "" {
			return errs.Invalid("源节点在该网络中不是活跃实例，无法迁移")
		}
		var dstCount int64
		if err := tx.Model(&entity.SDWANNodeNetwork{}).
			Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, dstNode.ID, network.ID).
			Count(&dstCount).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if dstCount > 0 {
			return errs.Invalid("目标节点已在该网络中，不支持重复迁移")
		}
		var running int64
		if err := tx.Model(&entity.SDWANMigration{}).
			Where("tenant_id = ? AND network_id = ? AND node_id = ? AND status IN ?",
				tenantID, network.ID, srcNode.ID, []string{"running", "verifying"}).
			Count(&running).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if running > 0 {
			return errs.Invalid("该节点在此网络中已有进行中的迁移任务")
		}

		// 目标节点按源节点的虚拟 IP/角色创建绑定，并签发同网段数据面证书。
		dst := &entity.SDWANNodeNetwork{
			Base: entity.Base{
				ID:         id.Next(),
				CreateBy:   userID,
				UpdateBy:   userID,
				CreateTime: now,
				UpdateTime: &now,
				Remark:     "迁移接管",
			},
			TenantID:      tenantID,
			NodeID:        dstNode.ID,
			NetworkID:     network.ID,
			SubnetID:      src.SubnetID,
			VirtualIP:     src.VirtualIP,
			Role:          src.Role,
			Tun:           src.Tun,
			Status:        "active",
			ConfigVersion: 0,
			JoinedAt:      &now,
		}
		if err := tx.Create(dst).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		certNetworks, err := s.sdwanNodeExpectedCertNetworksWithVIP(ctx, tx, tenantID, network.ID, dstNode.ID, network, src.VirtualIP)
		if err != nil {
			return err
		}
		pkiSvc := pki.New(tx, keyring)
		ca, err := pkiSvc.EnsureCA(ctx, pki.CARequest{TenantID: tenantID, NetworkID: network.ID, Kind: pki.CAKindECDSA})
		if err != nil {
			return err
		}
		if _, err := pkiSvc.Issue(ctx, pki.IssueRequest{
			TenantID:     tenantID,
			NetworkID:    network.ID,
			CAID:         ca.ID,
			NodeID:       dstNode.ID,
			Kind:         pki.KindNebula,
			CommonName:   dstNode.SN,
			Organization: "Showye",
			Networks:     certNetworks,
			Groups:       []string{src.Role},
			Lifetime:     pki.DefaultLeafLifetime,
			Remark:       "迁移接管",
			CreateBy:     userID,
		}); err != nil {
			return err
		}

		// 源节点离网（Agent 下一轮心跳不再包含该网络，自动停止实例）。
		if err := tx.Model(&entity.SDWANNodeNetwork{}).
			Where("id = ? AND tenant_id = ?", src.ID, tenantID).
			Updates(map[string]any{
				"status":         "leaving",
				"config_version": gorm.Expr("config_version + 1"),
				"update_by":      userID,
				"update_time":    now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		// 目标节点配置版本 +1，触发第一次下发。
		if err := tx.Model(&entity.SDWANNodeNetwork{}).
			Where("id = ? AND tenant_id = ?", dst.ID, tenantID).
			Updates(map[string]any{
				"config_version": gorm.Expr("config_version + 1"),
				"update_time":    now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		mode := strings.TrimSpace(req.Mode)
		if mode == "" {
			mode = "manual"
		}
		out = &entity.SDWANMigration{
			Base: entity.Base{
				ID:         id.Next(),
				CreateBy:   userID,
				UpdateBy:   userID,
				CreateTime: now,
				UpdateTime: &now,
			},
			TenantID:   tenantID,
			NetworkID:  network.ID,
			NodeID:     srcNode.ID,
			FromNodeID: srcNode.ID,
			ToNodeID:   dstNode.ID,
			Mode:       mode,
			Status:     "running",
			Step:       "switch",
			StartedAt:  &now,
		}
		return tx.Create(out).Error
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// VerifySDWANMigration 校验接管结果：目标节点必须已回执最新配置。
func (s *Service) VerifySDWANMigration(ctx context.Context, migrationID uint64, p *principal.Info) (*entity.SDWANMigration, error) {
	tenantID := sdwanTenantID(p)
	var out *entity.SDWANMigration
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var m entity.SDWANMigration
		if err := tx.Where("id = ? AND tenant_id = ?", migrationID, tenantID).Take(&m).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrNotFound
			}
			return errs.ErrDB.WithErr(err)
		}
		if m.Status != "running" && m.Status != "verifying" {
			return errs.Invalid("只有进行中的迁移可以校验（当前状态 " + m.Status + "）")
		}
		var dst entity.SDWANNodeNetwork
		if err := tx.Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, m.ToNodeID, m.NetworkID).
			Take(&dst).Error; err != nil {
			return errs.Invalid("目标节点绑定不存在，迁移无法完成")
		}
		if dst.Status != "active" {
			return errs.Invalid("目标节点绑定不是活跃状态")
		}
		var delivery entity.SDWANConfigDelivery
		err := tx.Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, m.ToNodeID, m.NetworkID).
			Order("id DESC").Take(&delivery).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && delivery.Status != "acked") {
			// 尚未回执：保持 running，等待 Agent 下一次心跳/回执。
			if err := tx.Model(&entity.SDWANMigration{}).Where("id = ? AND tenant_id = ?", m.ID, tenantID).
				Updates(map[string]any{
					"status":      "verifying",
					"step":        "await-ack",
					"error":       "目标节点尚未回执配置",
					"update_by":   sdwanUserID(p),
					"update_time": time.Now(),
				}).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
			return errs.Invalid("目标节点尚未回执配置，请稍后重试校验")
		}
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		now := time.Now()
		verify, _ := json.Marshal(map[string]any{
			"deliveryId": delivery.ID,
			"version":    delivery.Version,
			"ackedAt":    delivery.AckedAt,
			"nodeId":     m.ToNodeID,
			"networkId":  m.NetworkID,
		})
		if err := tx.Model(&entity.SDWANMigration{}).Where("id = ? AND tenant_id = ?", m.ID, tenantID).
			Updates(map[string]any{
				"status":      "done",
				"step":        "verified",
				"verify":      string(verify),
				"finished_at": now,
				"error":       "",
				"update_by":   sdwanUserID(p),
				"update_time": now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if err := tx.Model(&entity.SDWANNodeNetwork{}).
			Where("tenant_id = ? AND node_id = ? AND network_id = ? AND status = ?", tenantID, m.FromNodeID, m.NetworkID, "leaving").
			Updates(map[string]any{"status": "left", "update_time": now}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		m.Status, m.Step = "done", "verified"
		m.Verify, m.FinishedAt = string(verify), &now
		out = &m
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RollbackSDWANMigration 回切：撤销目标绑定，恢复源节点实例。
func (s *Service) RollbackSDWANMigration(ctx context.Context, migrationID uint64, p *principal.Info) (*entity.SDWANMigration, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	var out *entity.SDWANMigration
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var m entity.SDWANMigration
		if err := tx.Where("id = ? AND tenant_id = ?", migrationID, tenantID).Take(&m).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrNotFound
			}
			return errs.ErrDB.WithErr(err)
		}
		if m.Status == "rolledback" {
			return errs.Invalid("迁移已回切，无需重复操作")
		}
		now := time.Now()
		// 目标绑定软删除，释放 (node,network) 唯一键。
		if err := tx.Model(&entity.SDWANNodeNetwork{}).
			Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, m.ToNodeID, m.NetworkID).
			Updates(map[string]any{
				"status":         "left",
				"deleted":        now.UnixMilli(),
				"config_version": gorm.Expr("config_version + 1"),
				"update_by":      userID,
				"update_time":    now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		// 恢复源节点（leaving/left → active）并推进版本。
		if err := tx.Model(&entity.SDWANNodeNetwork{}).
			Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, m.FromNodeID, m.NetworkID).
			Updates(map[string]any{
				"status":         "active",
				"config_version": gorm.Expr("config_version + 1"),
				"update_by":      userID,
				"update_time":    now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if err := tx.Model(&entity.SDWANMigration{}).Where("id = ? AND tenant_id = ?", m.ID, tenantID).
			Updates(map[string]any{
				"status":      "rolledback",
				"step":        "rollback",
				"finished_at": now,
				"error":       "",
				"update_by":   userID,
				"update_time": now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		m.Status, m.Step, m.FinishedAt = "rolledback", "rollback", &now
		out = &m
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListSDWANMigrations 迁移任务列表。
func (s *Service) ListSDWANMigrations(ctx context.Context, networkID uint64, p *principal.Info) ([]entity.SDWANMigration, error) {
	tenantID := sdwanTenantID(p)
	q := s.Repo.DB.WithContext(ctx).Where("tenant_id = ?", tenantID)
	if networkID > 0 {
		q = q.Where("network_id = ?", networkID)
	}
	var rows []entity.SDWANMigration
	if err := q.Order("id DESC").Find(&rows).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return rows, nil
}
