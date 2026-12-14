package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件实现安全域 / 策略 / 临时授权 / 逃生授权的写路径（WS1-1f-B）。
//
// 关键约束：
//   - 所有查询/写入都带 tenant_id，跨租户访问一律按"不存在"处理；
//   - 策略在落库前必须通过 policy.ValidatePolicy（完整编译），否则 buildSnapshot 会把
//     整个租户标记为 broken 并 fail-closed，绝不能依赖 Reload 告警兜底；
//   - 软删除沿用显式 Updates(deleted/update_by/update_time)，确保 GORM 插件与
//     MySQL 唯一索引 (code, deleted) 语义一致。

const (
	sdwanPolicySourceManual = "manual"
)

var sdwanPolicyKinds = map[string]struct{}{
	policy.KindACL:    {},
	policy.KindDomain: {},
	policy.KindABAC:   {},
	policy.KindRelay:  {},
	policy.KindRoute:  {},
	policy.KindNAT:    {},
}

var sdwanPolicyActions = map[string]struct{}{
	policy.ActionAllow:  {},
	policy.ActionDeny:   {},
	policy.ActionReject: {},
	policy.ActionRelay:  {},
}

// SDWANSecurityDomainReq 安全域新增/修改入参。
type SDWANSecurityDomainReq struct {
	Name          string `json:"name" binding:"required,max=128"`
	Code          string `json:"code" binding:"required,max=64"`
	DefaultAction string `json:"defaultAction"` // allow|deny，默认 deny
	Priority      int    `json:"priority"`
	ZeroTrust     bool   `json:"zeroTrust"`
	Description   string `json:"description"`
}

// SDWANPolicyReq 策略新增/修改入参。
type SDWANPolicyReq struct {
	Name       string     `json:"name" binding:"max=128"`
	Kind       string     `json:"kind"` // 默认 acl
	SrcDomain  uint64     `json:"srcDomain,string"`
	DstDomain  uint64     `json:"dstDomain,string"`
	SrcCIDR    string     `json:"srcCidr"`
	DstCIDR    string     `json:"dstCidr"`
	Protocol   string     `json:"protocol"`
	Ports      string     `json:"ports"`
	Action     string     `json:"action" binding:"required"`
	Priority   int        `json:"priority"`
	Subject    string     `json:"subject"`
	NetworkIDs string     `json:"networkIds"`
	Enabled    *bool      `json:"enabled"`
	ValidFrom  *time.Time `json:"validFrom"`
	ValidTo    *time.Time `json:"validTo"`
}

// SDWANTempGrantReq 临时授权新增入参。
type SDWANTempGrantReq struct {
	Name      string     `json:"name" binding:"max=128"`
	PolicyID  uint64     `json:"policyId,string"`
	NodeID    uint64     `json:"nodeId,string"`
	SrcCIDR   string     `json:"srcCidr"`
	DstCIDR   string     `json:"dstCidr"`
	Protocol  string     `json:"protocol"`
	Ports     string     `json:"ports"`
	Reason    string     `json:"reason" binding:"max=512"`
	Scope     string     `json:"scope"`
	ValidFrom *time.Time `json:"validFrom"`
	ValidTo   *time.Time `json:"validTo"`
}

// SDWANEscapeGrantReq 逃生授权新增入参。
type SDWANEscapeGrantReq struct {
	NodeID    uint64     `json:"nodeId,string" binding:"required"`
	Reason    string     `json:"reason" binding:"max=512"`
	ValidFrom *time.Time `json:"validFrom"`
	ValidTo   *time.Time `json:"validTo"`
}

// SDWANSecurityDomainQuery 安全域列表查询条件。
type SDWANSecurityDomainQuery struct {
	Keyword  string `form:"keyword"`
	Page     int    `form:"page"`
	PageSize int    `form:"pageSize"`
}

// SDWANPolicyQuery 策略列表查询条件。
type SDWANPolicyQuery struct {
	Keyword  string `form:"keyword"`
	Kind     string `form:"kind"`
	Enabled  *int   `form:"enabled"`
	Page     int    `form:"page"`
	PageSize int    `form:"pageSize"`
}

// SDWANGrantQuery 授权列表查询条件（临时/逃生授权共用）。
type SDWANGrantQuery struct {
	Status   string `form:"status"`
	NodeID   uint64 `form:"nodeId"`
	Page     int    `form:"page"`
	PageSize int    `form:"pageSize"`
}

// ---------------------------------------------------------------------------
// 安全域
// ---------------------------------------------------------------------------

// ListSDWANSecurityDomains 分页查询安全域（严格租户隔离）。
func (s *Service) ListSDWANSecurityDomains(ctx context.Context, q *SDWANSecurityDomainQuery, p *principal.Info) ([]entity.SDWANSecurityDomain, int64, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, 0, err
	}
	tenantID := sdwanTenantID(p)
	var keyword string
	var page, pageSize int
	if q != nil {
		keyword = strings.TrimSpace(q.Keyword)
		page, pageSize = q.Page, q.PageSize
	}
	page, pageSize = normalizeSDWANPage(page, pageSize)

	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSecurityDomain{}).Where("tenant_id = ?", tenantID)
	if keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("(name LIKE ? OR code LIKE ?)", like, like)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANSecurityDomain, 0, pageSize)
	if err := tx.Order("priority ASC, id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// CreateSDWANSecurityDomain 创建安全域。
//
// Code 全局唯一（含跨租户），先做友好预检查，再由数据库唯一索引兜底并发。
func (s *Service) CreateSDWANSecurityDomain(ctx context.Context, req *SDWANSecurityDomainReq, p *principal.Info) (*entity.SDWANSecurityDomain, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	row := &entity.SDWANSecurityDomain{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
		},
		TenantID:      tenantID,
		Name:          strings.TrimSpace(req.Name),
		Code:          strings.TrimSpace(req.Code),
		DefaultAction: normalizeSDWANSecurityDomainAction(req.DefaultAction),
		Priority:      req.Priority,
		ZeroTrust:     req.ZeroTrust,
		Description:   strings.TrimSpace(req.Description),
	}
	if err := policy.ValidateSecurityDomain(*row); err != nil {
		return nil, err
	}
	if err := s.validateSDWANSecurityDomainCode(ctx, row.Code, 0); err != nil {
		return nil, err
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		if isSDWANDuplicateErr(err) {
			return nil, errs.Invalid("安全域编码已存在（编码需全局唯一）")
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	s.reloadSDWANPolicy(ctx)
	return row, nil
}

// GetSDWANSecurityDomain 获取安全域详情（跨租户返回不存在）。
func (s *Service) GetSDWANSecurityDomain(ctx context.Context, domainID uint64, p *principal.Info) (*entity.SDWANSecurityDomain, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	return s.loadSDWANSecurityDomain(ctx, sdwanTenantID(p), domainID)
}

// UpdateSDWANSecurityDomain 更新安全域。
func (s *Service) UpdateSDWANSecurityDomain(ctx context.Context, domainID uint64, req *SDWANSecurityDomainReq, p *principal.Info) (*entity.SDWANSecurityDomain, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	old, err := s.loadSDWANSecurityDomain(ctx, tenantID, domainID)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(req.Name)
	code := strings.TrimSpace(req.Code)
	description := strings.TrimSpace(req.Description)
	action := normalizeSDWANSecurityDomainAction(req.DefaultAction)

	next := *old
	next.Name = name
	next.Code = code
	next.DefaultAction = action
	next.Priority = req.Priority
	next.ZeroTrust = req.ZeroTrust
	next.Description = description
	if err := policy.ValidateSecurityDomain(next); err != nil {
		return nil, err
	}
	if code != old.Code {
		if err := s.validateSDWANSecurityDomainCode(ctx, code, domainID); err != nil {
			return nil, err
		}
	}

	now := time.Now()
	res := s.Repo.DB.WithContext(ctx).
		Model(&entity.SDWANSecurityDomain{}).
		Where("id = ? AND tenant_id = ?", domainID, tenantID).
		Updates(map[string]any{
			"name":           name,
			"code":           code,
			"default_action": action,
			"priority":       req.Priority,
			"zero_trust":     req.ZeroTrust,
			"description":    description,
			"update_by":      userID,
			"update_time":    now,
		})
	if res.Error != nil {
		if isSDWANDuplicateErr(res.Error) {
			return nil, errs.Invalid("安全域编码已存在（编码需全局唯一）")
		}
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrDomainNotFound
	}
	s.reloadSDWANPolicy(ctx)
	return s.loadSDWANSecurityDomain(ctx, tenantID, domainID)
}

// DeleteSDWANSecurityDomain 删除安全域（软删除）。
//
// 仍被策略引用时拒绝删除，避免策略指向不存在的安全域。
func (s *Service) DeleteSDWANSecurityDomain(ctx context.Context, domainID uint64, p *principal.Info) error {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return err
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row entity.SDWANSecurityDomain
		err := tx.Where("id = ? AND tenant_id = ?", domainID, tenantID).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errs.ErrDomainNotFound
		}
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}

		referenced, err := sdwanTableHas(ctx, tx, &entity.SDWANPolicy{},
			"tenant_id = ? AND (src_domain = ? OR dst_domain = ?)", tenantID, domainID, domainID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if referenced {
			return errs.Invalid("该安全域仍被策略引用，无法删除")
		}

		res := tx.Model(&entity.SDWANSecurityDomain{}).
			Where("id = ? AND tenant_id = ?", domainID, tenantID).
			Updates(map[string]any{
				"deleted":     now.UnixMilli(),
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrDomainNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.reloadSDWANPolicy(ctx)
	return nil
}

// ---------------------------------------------------------------------------
// 策略
// ---------------------------------------------------------------------------

// ListSDWANPolicies 分页查询策略（严格租户隔离）。
func (s *Service) ListSDWANPolicies(ctx context.Context, q *SDWANPolicyQuery, p *principal.Info) ([]entity.SDWANPolicy, int64, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, 0, err
	}
	tenantID := sdwanTenantID(p)
	var keyword, kind string
	var enabled *int
	var page, pageSize int
	if q != nil {
		keyword = strings.TrimSpace(q.Keyword)
		kind = strings.ToLower(strings.TrimSpace(q.Kind))
		enabled = q.Enabled
		page, pageSize = q.Page, q.PageSize
	}
	page, pageSize = normalizeSDWANPage(page, pageSize)

	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANPolicy{}).Where("tenant_id = ?", tenantID)
	if keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("(name LIKE ? OR src_cidr LIKE ? OR dst_cidr LIKE ?)", like, like, like)
	}
	if kind != "" {
		tx = tx.Where("kind = ?", kind)
	}
	if enabled != nil && (*enabled == 0 || *enabled == 1) {
		tx = tx.Where("enabled = ?", *enabled == 1)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANPolicy, 0, pageSize)
	if err := tx.Order("priority ASC, id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// CreateSDWANPolicy 创建策略。
//
// 必须在落库前完成完整编译校验：编译失败会让策略引擎把整个租户标记为 broken。
func (s *Service) CreateSDWANPolicy(ctx context.Context, req *SDWANPolicyReq, p *principal.Info) (*entity.SDWANPolicy, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	row := &entity.SDWANPolicy{
		Base: entity.Base{
			ID:         id.Next(), // 先分配 ID：编译错误信息会内嵌策略 ID
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
		},
		TenantID:   tenantID,
		Name:       strings.TrimSpace(req.Name),
		SrcDomain:  req.SrcDomain,
		DstDomain:  req.DstDomain,
		SrcCIDR:    strings.TrimSpace(req.SrcCIDR),
		DstCIDR:    strings.TrimSpace(req.DstCIDR),
		Ports:      strings.TrimSpace(req.Ports),
		Priority:   req.Priority,
		Subject:    strings.TrimSpace(req.Subject),
		NetworkIDs: strings.TrimSpace(req.NetworkIDs),
		Enabled:    enabled,
		ValidFrom:  req.ValidFrom,
		ValidTo:    req.ValidTo,
		Version:    1,
		Source:     sdwanPolicySourceManual,
	}
	if err := s.normalizeAndValidateSDWANPolicy(ctx, tenantID, row, req.Kind, req.Action, req.Protocol); err != nil {
		return nil, err
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	s.reloadSDWANPolicy(ctx)
	// 策略影响数据面防火墙：推进受影响网络的节点配置版本，触发 Agent 重新拉取。
	s.bumpSDWANPolicyConfigVersions(ctx, tenantID, row.NetworkIDs)
	return row, nil
}

// GetSDWANPolicy 获取策略详情（跨租户返回不存在）。
func (s *Service) GetSDWANPolicy(ctx context.Context, policyID uint64, p *principal.Info) (*entity.SDWANPolicy, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	return s.loadSDWANPolicy(ctx, sdwanTenantID(p), policyID)
}

// UpdateSDWANPolicy 更新策略，版本号自增。
func (s *Service) UpdateSDWANPolicy(ctx context.Context, policyID uint64, req *SDWANPolicyReq, p *principal.Info) (*entity.SDWANPolicy, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	old, err := s.loadSDWANPolicy(ctx, tenantID, policyID)
	if err != nil {
		return nil, err
	}

	enabled := old.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	next := *old
	next.Name = strings.TrimSpace(req.Name)
	next.SrcDomain = req.SrcDomain
	next.DstDomain = req.DstDomain
	next.SrcCIDR = strings.TrimSpace(req.SrcCIDR)
	next.DstCIDR = strings.TrimSpace(req.DstCIDR)
	next.Ports = strings.TrimSpace(req.Ports)
	next.Priority = req.Priority
	next.Subject = strings.TrimSpace(req.Subject)
	next.NetworkIDs = strings.TrimSpace(req.NetworkIDs)
	next.Enabled = enabled
	next.ValidFrom = req.ValidFrom
	next.ValidTo = req.ValidTo
	next.Version = old.Version + 1
	next.Source = old.Source
	next.CreateBy = old.CreateBy
	next.CreateTime = old.CreateTime

	if err := s.normalizeAndValidateSDWANPolicy(ctx, tenantID, &next, req.Kind, req.Action, req.Protocol); err != nil {
		return nil, err
	}

	now := time.Now()
	res := s.Repo.DB.WithContext(ctx).
		Model(&entity.SDWANPolicy{}).
		Where("id = ? AND tenant_id = ?", policyID, tenantID).
		Updates(map[string]any{
			"name":        next.Name,
			"kind":        next.Kind,
			"src_domain":  next.SrcDomain,
			"dst_domain":  next.DstDomain,
			"src_cidr":    next.SrcCIDR,
			"dst_cidr":    next.DstCIDR,
			"protocol":    next.Protocol,
			"ports":       next.Ports,
			"action":      next.Action,
			"priority":    next.Priority,
			"subject":     next.Subject,
			"network_ids": next.NetworkIDs,
			"enabled":     next.Enabled,
			"valid_from":  next.ValidFrom,
			"valid_to":    next.ValidTo,
			"version":     next.Version,
			"update_by":   userID,
			"update_time": now,
		})
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrPolicyNotFound
	}
	s.reloadSDWANPolicy(ctx)
	// 更新可能改动 NetworkIDs/端口/CIDR/动作：推进旧+新网络的节点配置版本。
	s.bumpSDWANPolicyConfigVersions(ctx, tenantID, old.NetworkIDs+","+next.NetworkIDs)
	return s.loadSDWANPolicy(ctx, tenantID, policyID)
}

// DeleteSDWANPolicy 删除策略（软删除）。
func (s *Service) DeleteSDWANPolicy(ctx context.Context, policyID uint64, p *principal.Info) error {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return err
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	// 删除前先取旧策略的 NetworkIDs：删除后需要推进这些网络的节点配置版本，
	// 让数据面防火墙尽快移除该策略产生的放行规则。
	var old entity.SDWANPolicy
	loadErr := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", policyID, tenantID).Take(&old).Error
	if loadErr != nil && !errors.Is(loadErr, gorm.ErrRecordNotFound) {
		return errs.ErrDB.WithErr(loadErr)
	}

	res := s.Repo.DB.WithContext(ctx).
		Model(&entity.SDWANPolicy{}).
		Where("id = ? AND tenant_id = ?", policyID, tenantID).
		Updates(map[string]any{
			"deleted":     now.UnixMilli(),
			"update_by":   userID,
			"update_time": now,
		})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrPolicyNotFound
	}
	s.reloadSDWANPolicy(ctx)
	s.bumpSDWANPolicyConfigVersions(ctx, tenantID, old.NetworkIDs)
	return nil
}

// ---------------------------------------------------------------------------
// 临时授权
// ---------------------------------------------------------------------------

// ListSDWANTempGrants 分页查询临时授权（严格租户隔离）。
func (s *Service) ListSDWANTempGrants(ctx context.Context, q *SDWANGrantQuery, p *principal.Info) ([]entity.SDWANTempGrant, int64, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, 0, err
	}
	tenantID := sdwanTenantID(p)
	var status string
	var nodeID uint64
	var page, pageSize int
	if q != nil {
		status = strings.ToLower(strings.TrimSpace(q.Status))
		nodeID = q.NodeID
		page, pageSize = q.Page, q.PageSize
	}
	page, pageSize = normalizeSDWANPage(page, pageSize)

	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTempGrant{}).Where("tenant_id = ?", tenantID)
	if status != "" {
		tx = tx.Where("status = ?", status)
	}
	if nodeID != 0 {
		tx = tx.Where("node_id = ?", nodeID)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANTempGrant, 0, pageSize)
	if err := tx.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// CreateSDWANTempGrant 创建临时授权，有效期与协议/CIDR/端口由策略引擎统一校验。
func (s *Service) CreateSDWANTempGrant(ctx context.Context, req *SDWANTempGrantReq, p *principal.Info) (*entity.SDWANTempGrant, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	if req.PolicyID != 0 {
		exists, err := sdwanTableHas(ctx, s.Repo.DB, &entity.SDWANPolicy{},
			"id = ? AND tenant_id = ?", req.PolicyID, tenantID)
		if err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
		if !exists {
			return nil, errs.ErrPolicyNotFound
		}
	}
	if req.NodeID != 0 {
		if _, err := s.loadSDWANNode(ctx, tenantID, req.NodeID); err != nil {
			return nil, err
		}
	}

	grant, err := s.Policy.CreateTempGrant(ctx, policy.GrantSpec{
		TenantID:   tenantID,
		Name:       req.Name,
		PolicyID:   req.PolicyID,
		NodeID:     req.NodeID,
		ApprovedBy: userID,
		SrcCIDR:    req.SrcCIDR,
		DstCIDR:    req.DstCIDR,
		Protocol:   req.Protocol,
		Ports:      req.Ports,
		Reason:     req.Reason,
		Scope:      req.Scope,
		ValidFrom:  timeValue(req.ValidFrom),
		ValidTo:    timeValue(req.ValidTo),
	})
	if err != nil {
		return nil, err
	}
	return grant, nil
}

// GetSDWANTempGrant 获取临时授权详情（跨租户返回不存在）。
func (s *Service) GetSDWANTempGrant(ctx context.Context, grantID uint64, p *principal.Info) (*entity.SDWANTempGrant, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	var row entity.SDWANTempGrant
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", grantID, sdwanTenantID(p)).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrGrantNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &row, nil
}

// RevokeSDWANTempGrant 撤销临时授权（重复撤销幂等成功）。
func (s *Service) RevokeSDWANTempGrant(ctx context.Context, grantID uint64, p *principal.Info) error {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return err
	}
	err := s.Policy.RevokeTempGrant(ctx, sdwanTenantID(p), grantID)
	if errors.Is(err, errs.ErrGrantNotFound) {
		return errs.ErrGrantNotFound
	}
	return err
}

// ---------------------------------------------------------------------------
// 逃生授权
// ---------------------------------------------------------------------------

// ListSDWANEscapeGrants 分页查询逃生授权（严格租户隔离）。
func (s *Service) ListSDWANEscapeGrants(ctx context.Context, q *SDWANGrantQuery, p *principal.Info) ([]entity.SDWANEscapeGrant, int64, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, 0, err
	}
	tenantID := sdwanTenantID(p)
	var status string
	var nodeID uint64
	var page, pageSize int
	if q != nil {
		status = strings.ToLower(strings.TrimSpace(q.Status))
		nodeID = q.NodeID
		page, pageSize = q.Page, q.PageSize
	}
	page, pageSize = normalizeSDWANPage(page, pageSize)

	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANEscapeGrant{}).Where("tenant_id = ?", tenantID)
	if status != "" {
		tx = tx.Where("status = ?", status)
	}
	if nodeID != 0 {
		tx = tx.Where("node_id = ?", nodeID)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANEscapeGrant, 0, pageSize)
	if err := tx.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// CreateSDWANEscapeGrant 创建逃生授权。节点必填且属于当前租户，有效期上限 24 小时。
func (s *Service) CreateSDWANEscapeGrant(ctx context.Context, req *SDWANEscapeGrantReq, p *principal.Info) (*entity.SDWANEscapeGrant, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	if req.NodeID == 0 {
		return nil, errs.Invalid("逃生授权必须指定节点")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	if _, err := s.loadSDWANNode(ctx, tenantID, req.NodeID); err != nil {
		return nil, err
	}

	grant, err := s.Policy.CreateEscapeGrant(ctx, policy.GrantSpec{
		TenantID:   tenantID,
		NodeID:     req.NodeID,
		ApprovedBy: userID,
		Reason:     req.Reason,
		Scope:      policy.ScopeEscape,
		ValidFrom:  timeValue(req.ValidFrom),
		ValidTo:    timeValue(req.ValidTo),
	})
	if err != nil {
		return nil, err
	}
	return grant, nil
}

// RevokeSDWANEscapeGrant 撤销逃生授权（重复撤销幂等成功）。
func (s *Service) RevokeSDWANEscapeGrant(ctx context.Context, grantID uint64, p *principal.Info) error {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return err
	}
	err := s.Policy.RevokeEscapeGrant(ctx, sdwanTenantID(p), grantID)
	if errors.Is(err, errs.ErrGrantNotFound) {
		return errs.ErrGrantNotFound
	}
	return err
}

// ReclaimSDWANExpiredGrants 回收当前租户已过期的临时/逃生授权，返回处理行数。
func (s *Service) ReclaimSDWANExpiredGrants(ctx context.Context, p *principal.Info) (int64, error) {
	if err := s.requireSDWANPolicyEngine(); err != nil {
		return 0, err
	}
	return s.Policy.ReclaimExpiredForTenant(ctx, sdwanTenantID(p), time.Now())
}

// ---------------------------------------------------------------------------
// 内部辅助
// ---------------------------------------------------------------------------

func (s *Service) requireSDWANPolicyEngine() error {
	if s.Policy == nil {
		return sdwanRuntimeErr("策略引擎")
	}
	return nil
}

// loadSDWANSecurityDomain 按租户加载安全域；越权与不存在同样返回 ErrDomainNotFound。
func (s *Service) loadSDWANSecurityDomain(ctx context.Context, tenantID, domainID uint64) (*entity.SDWANSecurityDomain, error) {
	var row entity.SDWANSecurityDomain
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", domainID, tenantID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrDomainNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &row, nil
}

// loadSDWANPolicy 按租户加载策略；越权与不存在同样返回 ErrPolicyNotFound。
func (s *Service) loadSDWANPolicy(ctx context.Context, tenantID, policyID uint64) (*entity.SDWANPolicy, error) {
	var row entity.SDWANPolicy
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", policyID, tenantID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrPolicyNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &row, nil
}

// validateSDWANSecurityDomainCode 校验编码全局唯一（excludeID 用于更新时排除自身）。
func (s *Service) validateSDWANSecurityDomainCode(ctx context.Context, code string, excludeID uint64) error {
	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSecurityDomain{}).Where("code = ?", code)
	if excludeID != 0 {
		tx = tx.Where("id <> ?", excludeID)
	}
	var count int64
	if err := tx.Count(&count).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if count > 0 {
		return errs.Invalid("安全域编码已存在（编码需全局唯一）")
	}
	return nil
}

func normalizeSDWANSecurityDomainAction(raw string) string {
	action := strings.ToLower(strings.TrimSpace(raw))
	if action == "" {
		return policy.DefaultDeny
	}
	return action
}

// normalizeAndValidateSDWANPolicy 归一化并校验策略，仅在全部通过后才允许落库。
func (s *Service) normalizeAndValidateSDWANPolicy(ctx context.Context, tenantID uint64, row *entity.SDWANPolicy, rawKind, rawAction, rawProtocol string) error {
	kind, err := normalizeSDWANPolicyKind(rawKind)
	if err != nil {
		return err
	}
	action, err := normalizeSDWANPolicyAction(rawAction)
	if err != nil {
		return err
	}
	proto, err := normalizeSDWANPolicyProtocol(rawProtocol)
	if err != nil {
		return err
	}
	row.Kind = kind
	row.Action = action
	row.Protocol = proto

	if row.ValidFrom != nil && row.ValidTo != nil && !row.ValidTo.After(*row.ValidFrom) {
		return errs.Invalid("策略失效时间必须晚于生效时间")
	}
	if row.Subject != "" && row.Subject != "{}" && !json.Valid([]byte(row.Subject)) {
		return errs.Invalid("ABAC 条件必须是合法的 JSON")
	}
	if err := s.validateSDWANPolicyDomains(ctx, tenantID, row.SrcDomain, row.DstDomain); err != nil {
		return err
	}
	if err := s.validateSDWANPolicyNetworkIDs(ctx, tenantID, row.NetworkIDs); err != nil {
		return err
	}
	// 完整编译校验，失败会让整个租户 fail-closed，必须在落库前拦截。
	return policy.ValidatePolicy(*row)
}

func normalizeSDWANPolicyKind(raw string) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "" {
		return policy.KindACL, nil
	}
	if _, ok := sdwanPolicyKinds[kind]; !ok {
		return "", errs.Invalid(fmt.Sprintf("策略类型非法: %q（可选 acl/domain/abac/relay/route/nat）", raw))
	}
	return kind, nil
}

func normalizeSDWANPolicyAction(raw string) (string, error) {
	action := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := sdwanPolicyActions[action]; !ok {
		return "", errs.Invalid(fmt.Sprintf("策略动作非法: %q（可选 allow/deny/reject/relay）", raw))
	}
	return action, nil
}

// normalizeSDWANPolicyProtocol 与策略引擎 normalizeProto 保持一致的协议归一化。
func normalizeSDWANPolicyProtocol(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "any", "*", "all":
		return "", nil
	case "6", "tcp":
		return "tcp", nil
	case "17", "udp":
		return "udp", nil
	case "1", "icmp":
		return "icmp", nil
	default:
		return "", errs.Invalid(fmt.Sprintf("策略协议非法: %q（可选 tcp/udp/icmp/any）", raw))
	}
}

// validateSDWANPolicyDomains 校验引用的安全域存在且属于当前租户。
func (s *Service) validateSDWANPolicyDomains(ctx context.Context, tenantID uint64, domainIDs ...uint64) error {
	for _, domainID := range domainIDs {
		if domainID == 0 {
			continue
		}
		exists, err := sdwanTableHas(ctx, s.Repo.DB, &entity.SDWANSecurityDomain{},
			"id = ? AND tenant_id = ?", domainID, tenantID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if !exists {
			return errs.ErrDomainNotFound
		}
	}
	return nil
}

// validateSDWANPolicyNetworkIDs 校验逗号分隔的网络 ID 均存在且属于当前租户。
func (s *Service) validateSDWANPolicyNetworkIDs(ctx context.Context, tenantID uint64, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" || strings.EqualFold(raw, "any") {
		return nil
	}
	seen := make(map[uint64]struct{})
	ids := make([]uint64, 0)
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		v, err := strconv.ParseUint(item, 10, 64)
		if err != nil || v == 0 {
			return errs.Invalid("虚拟网络 ID 列表非法: " + raw)
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		ids = append(ids, v)
	}
	if len(ids) == 0 {
		return nil
	}
	var count int64
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNetwork{}).
		Where("tenant_id = ? AND id IN ?", tenantID, ids).
		Count(&count).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if count != int64(len(ids)) {
		return errs.ErrNetworkNotFound
	}
	return nil
}

// timeValue 将可选时间转为零值时间（引擎约定零值表示由当前时刻补全）。
func timeValue(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
