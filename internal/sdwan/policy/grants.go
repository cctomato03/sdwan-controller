package policy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// GrantSpec 描述一次临时授权/逃生授权的创建参数。
//
// ValidFrom 为空表示从当前时刻生效；ValidTo 必填。临时授权有效期不得小于
// MinGrantValidity（指标 31），逃生授权还不得超过 MaxEscapeValidity（指标 47）。
type GrantSpec struct {
	TenantID   uint64
	Name       string
	PolicyID   uint64
	NodeID     uint64
	ApprovedBy uint64
	SrcCIDR    string
	DstCIDR    string
	Protocol   string
	Ports      string
	Reason     string
	Scope      string
	ValidFrom  time.Time
	ValidTo    time.Time
}

// validateGrantWindow 校验授权有效期并补全默认生效时间。
func (e *Engine) validateGrantWindow(from, to time.Time, max time.Duration) (time.Time, time.Time, error) {
	now := e.clock()
	if from.IsZero() {
		from = now
	}
	if to.IsZero() {
		return time.Time{}, time.Time{}, errs.Invalid("授权必须设置失效时间")
	}
	if !to.After(from) {
		return time.Time{}, time.Time{}, errs.Invalid("授权失效时间必须晚于生效时间")
	}
	if !to.After(now) {
		return time.Time{}, time.Time{}, errs.Invalid("授权已过期，请设置更晚的失效时间")
	}
	if d := to.Sub(from); d < MinGrantValidity {
		return time.Time{}, time.Time{}, errs.Invalid("授权有效期不得小于 1 分钟")
	} else if max > 0 && d > max {
		return time.Time{}, time.Time{}, errs.Invalid(fmt.Sprintf("授权有效期不得超过 %s", max))
	}
	return from, to, nil
}

// normalizeGrantSpec 校验并归一化授权条件，返回可直接落库的字段。
func normalizeGrantSpec(spec GrantSpec) (proto, ports string, err error) {
	if spec.TenantID == 0 {
		return "", "", errs.Invalid("缺少租户")
	}
	proto = normalizeProto(spec.Protocol)
	switch proto {
	case "", "tcp", "udp", "icmp":
	default:
		return "", "", errs.Invalid("协议非法: " + spec.Protocol)
	}
	if _, err := parsePrefixList(spec.SrcCIDR); err != nil {
		return "", "", errs.InvalidErr(fmt.Errorf("源地址: %w", err))
	}
	if _, err := parsePrefixList(spec.DstCIDR); err != nil {
		return "", "", errs.InvalidErr(fmt.Errorf("目的地址: %w", err))
	}
	if proto == "icmp" {
		// ICMP 没有端口语义，避免落库后编译出的条件永远不命中。
		return proto, "", nil
	}
	if _, err := parsePortList(spec.Ports); err != nil {
		return "", "", errs.InvalidErr(fmt.Errorf("端口: %w", err))
	}
	return proto, strings.TrimSpace(spec.Ports), nil
}

// CreateTempGrant 创建临时授权（指标 24/31）。授权立即写库并尝试发布新快照。
func (e *Engine) CreateTempGrant(ctx context.Context, spec GrantSpec) (*entity.SDWANTempGrant, error) {
	if e.db == nil {
		return nil, fmt.Errorf("策略引擎未绑定数据库")
	}
	scope := normalizeToken(spec.Scope)
	switch scope {
	case "", ScopePolicy, ScopeSession:
	default:
		return nil, errs.Invalid("临时授权作用域非法: " + spec.Scope)
	}
	if scope == "" {
		scope = ScopePolicy
	}
	proto, ports, err := normalizeGrantSpec(spec)
	if err != nil {
		return nil, err
	}
	from, to, err := e.validateGrantWindow(spec.ValidFrom, spec.ValidTo, 0)
	if err != nil {
		return nil, err
	}

	now := e.clock()
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = "temp-grant"
	}
	grant := &entity.SDWANTempGrant{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   spec.ApprovedBy,
			CreateTime: now,
		},
		TenantID:   spec.TenantID,
		Name:       name,
		PolicyID:   spec.PolicyID,
		NodeID:     spec.NodeID,
		SrcCIDR:    strings.TrimSpace(spec.SrcCIDR),
		DstCIDR:    strings.TrimSpace(spec.DstCIDR),
		Protocol:   proto,
		Ports:      ports,
		Reason:     strings.TrimSpace(spec.Reason),
		ApprovedBy: spec.ApprovedBy,
		ValidFrom:  from,
		ValidTo:    to,
		Status:     "active",
		Scope:      scope,
	}
	if err := e.db.WithContext(ctx).Create(grant).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	e.reloadQuietly(ctx)
	return grant, nil
}

// CreateEscapeGrant 创建逃生授权（指标 47）。逃生授权是节点级绕过，
// 因此必须指定 NodeID，且有效期受 MaxEscapeValidity 约束。
func (e *Engine) CreateEscapeGrant(ctx context.Context, spec GrantSpec) (*entity.SDWANEscapeGrant, error) {
	if e.db == nil {
		return nil, fmt.Errorf("策略引擎未绑定数据库")
	}
	if spec.TenantID == 0 {
		return nil, errs.Invalid("缺少租户")
	}
	if spec.NodeID == 0 {
		return nil, errs.Invalid("逃生授权必须指定节点")
	}
	from, to, err := e.validateGrantWindow(spec.ValidFrom, spec.ValidTo, MaxEscapeValidity)
	if err != nil {
		return nil, err
	}

	now := e.clock()
	grant := &entity.SDWANEscapeGrant{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   spec.ApprovedBy,
			CreateTime: now,
		},
		TenantID:   spec.TenantID,
		NodeID:     spec.NodeID,
		Reason:     strings.TrimSpace(spec.Reason),
		Scope:      ScopeEscape,
		ValidFrom:  from,
		ValidTo:    to,
		Status:     "active",
		ApprovedBy: spec.ApprovedBy,
	}
	if err := e.db.WithContext(ctx).Create(grant).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	e.reloadQuietly(ctx)
	return grant, nil
}

// ReclaimExpired 回收所有租户已过期的临时授权与逃生授权，返回处理行数。
// 仅供后台周期任务使用；面向租户请求的管理接口必须用 ReclaimExpiredForTenant。
func (e *Engine) ReclaimExpired(ctx context.Context, now time.Time) (int64, error) {
	return e.reclaimExpired(ctx, 0, now)
}

// ReclaimExpiredForTenant 只回收指定租户的过期授权。
// tenantID 为 0 时拒绝，避免管理接口越权回收其他租户数据（指标 31/47）。
func (e *Engine) ReclaimExpiredForTenant(ctx context.Context, tenantID uint64, now time.Time) (int64, error) {
	if tenantID == 0 {
		return 0, errs.Invalid("缺少租户")
	}
	return e.reclaimExpired(ctx, tenantID, now)
}

// reclaimExpired 执行回收；tenantID=0 表示不限制租户（内部任务专用）。
func (e *Engine) reclaimExpired(ctx context.Context, tenantID uint64, now time.Time) (int64, error) {
	if e.db == nil {
		return 0, fmt.Errorf("策略引擎未绑定数据库")
	}
	if now.IsZero() {
		now = e.clock()
	}
	db := e.db.WithContext(ctx)
	updates := map[string]any{"status": "expired", "reclaimed_at": now}
	var total int64
	for _, model := range []any{&entity.SDWANTempGrant{}, &entity.SDWANEscapeGrant{}} {
		q := db.Model(model).Where("status = ? AND valid_to <= ?", "active", now)
		if tenantID != 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		res := q.Updates(updates)
		if res.Error != nil {
			return total, errs.ErrDB.WithErr(res.Error)
		}
		total += res.RowsAffected
	}
	if total > 0 {
		e.reloadQuietly(ctx)
	}
	return total, nil
}

// RevokeTempGrant 手动撤销临时授权。租户不匹配一律按不存在处理（指标 37）。
func (e *Engine) RevokeTempGrant(ctx context.Context, tenantID, grantID uint64) error {
	if tenantID == 0 || grantID == 0 {
		return errs.Invalid("缺少租户或授权 ID")
	}
	return e.revoke(ctx, &entity.SDWANTempGrant{}, tenantID, grantID)
}

// RevokeEscapeGrant 手动撤销逃生授权。
func (e *Engine) RevokeEscapeGrant(ctx context.Context, tenantID, grantID uint64) error {
	if tenantID == 0 || grantID == 0 {
		return errs.Invalid("缺少租户或授权 ID")
	}
	return e.revoke(ctx, &entity.SDWANEscapeGrant{}, tenantID, grantID)
}

// revoke 将授权标记为 revoked；已撤销/已过期视为幂等成功。
func (e *Engine) revoke(ctx context.Context, model any, tenantID, grantID uint64) error {
	db := e.db.WithContext(ctx)
	var status string
	if err := db.Model(model).
		Select("status").
		Where("id = ? AND tenant_id = ?", grantID, tenantID).
		Limit(1).
		Scan(&status).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if status == "" {
		return errs.ErrGrantNotFound
	}
	if status != "active" {
		return nil
	}
	res := db.Model(model).
		Where("id = ? AND tenant_id = ? AND status = ?", grantID, tenantID, "active").
		Updates(map[string]any{"status": "revoked", "reclaimed_at": e.clock()})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		// 并发撤销：再次读取确认最终状态。
		var current string
		if err := db.Model(model).Select("status").
			Where("id = ? AND tenant_id = ?", grantID, tenantID).
			Limit(1).Scan(&current).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if current == "" {
			return errs.ErrGrantNotFound
		}
		return nil
	}
	e.reloadQuietly(ctx)
	return nil
}

// reloadQuietly 立即尝试发布新快照。失败不影响已落库的变更：
// 后台周期刷新会重试，错误可通过 LastError/Warnings 观察。
func (e *Engine) reloadQuietly(ctx context.Context) {
	_ = e.Reload(ctx)
}
