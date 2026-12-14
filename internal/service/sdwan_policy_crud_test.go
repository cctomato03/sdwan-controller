package service

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件覆盖 WS1-1f-B：安全域 / 策略 / 临时授权 / 逃生授权的服务层写路径。
// 重点验证：落库前完整编译、租户隔离、引用约束、引擎委托与过期回收。

func newSDWANPolicyCRUDTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	svc, db := newSDWANPolicyTestService(t)
	svc.Policy = policy.New(db)
	if err := svc.Policy.Reload(context.Background()); err != nil {
		t.Fatalf("初始加载策略快照失败: %v", err)
	}
	return svc, db
}

func aclPolicyReq(name string) *SDWANPolicyReq {
	return &SDWANPolicyReq{
		Name:     name,
		Kind:     policy.KindACL,
		SrcCIDR:  "10.10.0.0/24",
		DstCIDR:  "10.20.0.0/24",
		Protocol: "tcp",
		Ports:    "80",
		Action:   policy.ActionAllow,
	}
}

func TestSDWANSecurityDomainCRUD(t *testing.T) {
	svc, _ := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	d, err := svc.CreateSDWANSecurityDomain(ctx, &SDWANSecurityDomainReq{Name: "办公", Code: "office"}, p1)
	if err != nil {
		t.Fatalf("创建安全域失败: %v", err)
	}
	if d.ID == 0 || d.TenantID != 1 {
		t.Fatalf("安全域字段异常: %+v", d)
	}
	if d.DefaultAction != policy.DefaultDeny {
		t.Fatalf("默认动作应回退为 deny，实际 %q", d.DefaultAction)
	}

	list, total, err := svc.ListSDWANSecurityDomains(ctx, &SDWANSecurityDomainQuery{Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("列出安全域失败: %v", err)
	}
	if total != 1 || len(list) != 1 {
		t.Fatalf("期望本租户 1 条安全域，实际 total=%d len=%d", total, len(list))
	}

	got, err := svc.GetSDWANSecurityDomain(ctx, d.ID, p1)
	if err != nil || got.Code != "office" {
		t.Fatalf("获取安全域失败: %+v, %v", got, err)
	}

	// 编码全局唯一：其他租户复用同一编码也必须拒绝。
	_, err = svc.CreateSDWANSecurityDomain(ctx, &SDWANSecurityDomainReq{Name: "分支", Code: "office"}, p2)
	requireSDWANMessage(t, err, "安全域编码已存在")

	// 跨租户访问按不存在处理。
	_, err = svc.GetSDWANSecurityDomain(ctx, d.ID, p2)
	requireSDWANCode(t, err, errs.ErrDomainNotFound.Code)

	upd, err := svc.UpdateSDWANSecurityDomain(ctx, d.ID, &SDWANSecurityDomainReq{
		Name: "办公区", Code: "office", DefaultAction: "allow",
	}, p1)
	if err != nil {
		t.Fatalf("更新安全域失败: %v", err)
	}
	if upd.Name != "办公区" || upd.DefaultAction != policy.DefaultAllow {
		t.Fatalf("更新未生效: %+v", upd)
	}

	if err := svc.DeleteSDWANSecurityDomain(ctx, d.ID, p1); err != nil {
		t.Fatalf("删除安全域失败: %v", err)
	}
	_, err = svc.GetSDWANSecurityDomain(ctx, d.ID, p1)
	requireSDWANCode(t, err, errs.ErrDomainNotFound.Code)
}

func TestSDWANSecurityDomainDeleteReferenced(t *testing.T) {
	svc, _ := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	d, err := svc.CreateSDWANSecurityDomain(ctx, &SDWANSecurityDomainReq{Name: "被引用", Code: "referenced"}, p)
	if err != nil {
		t.Fatalf("创建安全域失败: %v", err)
	}
	req := aclPolicyReq("引用安全域")
	req.SrcDomain = d.ID
	if _, err := svc.CreateSDWANPolicy(ctx, req, p); err != nil {
		t.Fatalf("创建引用安全域的策略失败: %v", err)
	}
	err = svc.DeleteSDWANSecurityDomain(ctx, d.ID, p)
	requireSDWANMessage(t, err, "仍被策略引用")
}

func TestSDWANPolicyRejectsBeforePersist(t *testing.T) {
	svc, db := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	from := time.Now().Add(time.Hour)
	after := time.Now().Add(-time.Hour)

	cases := []struct {
		name string
		req  *SDWANPolicyReq
	}{
		{"非法动作", func() *SDWANPolicyReq { r := aclPolicyReq("非法动作"); r.Action = "maybe"; return r }()},
		{"空动作", func() *SDWANPolicyReq { r := aclPolicyReq("空动作"); r.Action = ""; return r }()},
		{"非法协议", func() *SDWANPolicyReq { r := aclPolicyReq("非法协议"); r.Protocol = "sctp"; return r }()},
		{"非法类型", func() *SDWANPolicyReq { r := aclPolicyReq("非法类型"); r.Kind = "weird"; return r }()},
		{"非法CIDR", func() *SDWANPolicyReq { r := aclPolicyReq("非法CIDR"); r.SrcCIDR = "10.0.0.0/33"; return r }()},
		{"非法有效期", func() *SDWANPolicyReq {
			r := aclPolicyReq("非法有效期")
			r.ValidFrom = &from
			r.ValidTo = &after
			return r
		}()},
		{"非法ABAC条件", func() *SDWANPolicyReq {
			r := aclPolicyReq("非法ABAC条件")
			r.Kind = policy.KindABAC
			r.Subject = "{oops"
			return r
		}()},
		{"未知安全域", func() *SDWANPolicyReq { r := aclPolicyReq("未知安全域"); r.SrcDomain = 999999; return r }()},
		{"未知虚拟网络", func() *SDWANPolicyReq { r := aclPolicyReq("未知虚拟网络"); r.NetworkIDs = "999999"; return r }()},
	}

	for _, c := range cases {
		if _, err := svc.CreateSDWANPolicy(ctx, c.req, p); err == nil {
			t.Fatalf("%s：应被拒绝", c.name)
		}
		if n := sdwanCount(t, db, &entity.SDWANPolicy{}, "id > 0"); n != 0 {
			t.Fatalf("%s：校验失败时不应落库，实际 %d 条", c.name, n)
		}
	}

	// 校验失败的写入不能污染引擎快照。
	if w := svc.Policy.Warnings(); len(w) != 0 {
		t.Fatalf("校验失败后引擎不应产生告警: %v", w)
	}
}

func TestSDWANPolicyCRUDAndSnapshot(t *testing.T) {
	svc, _ := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	v1 := svc.Policy.Version()
	pol, err := svc.CreateSDWANPolicy(ctx, aclPolicyReq("允许办公"), p1)
	if err != nil {
		t.Fatalf("创建策略失败: %v", err)
	}
	if pol.Version != 1 || pol.Source != sdwanPolicySourceManual || !pol.Enabled {
		t.Fatalf("新策略字段异常: %+v", pol)
	}
	if svc.Policy.Version() <= v1 {
		t.Fatalf("创建策略后快照应刷新：版本 %d 未大于 %d", svc.Policy.Version(), v1)
	}
	if w := svc.Policy.Warnings(); len(w) != 0 {
		t.Fatalf("合法策略不应产生告警: %v", w)
	}

	got, err := svc.GetSDWANPolicy(ctx, pol.ID, p1)
	if err != nil || got.Name != "允许办公" {
		t.Fatalf("获取策略失败: %+v, %v", got, err)
	}

	list, total, err := svc.ListSDWANPolicies(ctx, &SDWANPolicyQuery{Page: 1, PageSize: 10}, p1)
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("列出策略失败: total=%d len=%d err=%v", total, len(list), err)
	}

	updReq := aclPolicyReq("拒绝办公")
	updReq.Action = policy.ActionDeny
	upd, err := svc.UpdateSDWANPolicy(ctx, pol.ID, updReq, p1)
	if err != nil {
		t.Fatalf("更新策略失败: %v", err)
	}
	if upd.Version != 2 || upd.Action != policy.ActionDeny {
		t.Fatalf("更新后版本/动作异常: %+v", upd)
	}

	// 跨租户访问与删除均按不存在处理。
	_, err = svc.GetSDWANPolicy(ctx, pol.ID, p2)
	requireSDWANCode(t, err, errs.ErrPolicyNotFound.Code)
	err = svc.DeleteSDWANPolicy(ctx, pol.ID, p2)
	requireSDWANCode(t, err, errs.ErrPolicyNotFound.Code)

	if err := svc.DeleteSDWANPolicy(ctx, pol.ID, p1); err != nil {
		t.Fatalf("删除策略失败: %v", err)
	}
	_, err = svc.GetSDWANPolicy(ctx, pol.ID, p1)
	requireSDWANCode(t, err, errs.ErrPolicyNotFound.Code)
}

func TestSDWANPolicyUnknownReferences(t *testing.T) {
	svc, _ := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	req := aclPolicyReq("未知安全域")
	req.DstDomain = 888888
	_, err := svc.CreateSDWANPolicy(ctx, req, p)
	requireSDWANCode(t, err, errs.ErrDomainNotFound.Code)

	req = aclPolicyReq("未知网络")
	req.NetworkIDs = "777777"
	_, err = svc.CreateSDWANPolicy(ctx, req, p)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)
}

func TestSDWANTempGrantLifecycle(t *testing.T) {
	svc, _ := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)
	node := mustCreateSDWANNode(t, svc, p1, "SN-TEMP-1")

	validTo := time.Now().Add(time.Hour)
	grant, err := svc.CreateSDWANTempGrant(ctx, &SDWANTempGrantReq{
		Name:     "临时运维",
		NodeID:   node.ID,
		SrcCIDR:  "10.0.0.0/24",
		DstCIDR:  "10.1.0.0/24",
		Protocol: "tcp",
		Ports:    "443",
		Reason:   "故障排查",
		ValidTo:  &validTo,
	}, p1)
	if err != nil {
		t.Fatalf("创建临时授权失败: %v", err)
	}
	if grant.Status != "active" || grant.TenantID != 1 || grant.ApprovedBy != p1.UserID {
		t.Fatalf("临时授权字段异常: %+v", grant)
	}

	got, err := svc.GetSDWANTempGrant(ctx, grant.ID, p1)
	if err != nil || got.ID != grant.ID {
		t.Fatalf("获取临时授权失败: %+v, %v", got, err)
	}
	list, total, err := svc.ListSDWANTempGrants(ctx, &SDWANGrantQuery{Status: "active", NodeID: node.ID, Page: 1, PageSize: 10}, p1)
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("列出临时授权失败: total=%d len=%d err=%v", total, len(list), err)
	}

	// 缺少失效时间由引擎拒绝。
	_, err = svc.CreateSDWANTempGrant(ctx, &SDWANTempGrantReq{NodeID: node.ID}, p1)
	requireSDWANMessage(t, err, "授权必须设置失效时间")

	// 引用不存在的策略/节点。
	_, err = svc.CreateSDWANTempGrant(ctx, &SDWANTempGrantReq{PolicyID: 999999, ValidTo: &validTo}, p1)
	requireSDWANCode(t, err, errs.ErrPolicyNotFound.Code)
	_, err = svc.CreateSDWANTempGrant(ctx, &SDWANTempGrantReq{NodeID: 999999, ValidTo: &validTo}, p1)
	requireSDWANCode(t, err, errs.ErrNodeNotFound.Code)

	// 跨租户不可见、不可撤销。
	_, err = svc.GetSDWANTempGrant(ctx, grant.ID, p2)
	requireSDWANCode(t, err, errs.ErrGrantNotFound.Code)
	err = svc.RevokeSDWANTempGrant(ctx, grant.ID, p2)
	requireSDWANCode(t, err, errs.ErrGrantNotFound.Code)

	// 本租户撤销生效且幂等。
	if err := svc.RevokeSDWANTempGrant(ctx, grant.ID, p1); err != nil {
		t.Fatalf("撤销临时授权失败: %v", err)
	}
	got, err = svc.GetSDWANTempGrant(ctx, grant.ID, p1)
	if err != nil || got.Status != "revoked" || got.ReclaimedAt == nil {
		t.Fatalf("撤销后状态异常: %+v, %v", got, err)
	}
	if err := svc.RevokeSDWANTempGrant(ctx, grant.ID, p1); err != nil {
		t.Fatalf("重复撤销应幂等成功: %v", err)
	}
}

func TestSDWANReclaimExpiredGrants(t *testing.T) {
	svc, db := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()

	past := time.Now().Add(-2 * time.Hour)
	newExpired := func(tenantID uint64, name string) *entity.SDWANTempGrant {
		return &entity.SDWANTempGrant{
			Base:      entity.Base{ID: id.Next(), CreateTime: past},
			TenantID:  tenantID,
			Name:      name,
			ValidFrom: past.Add(-time.Hour),
			ValidTo:   past,
			Status:    "active",
			Scope:     policy.ScopePolicy,
		}
	}
	own := newExpired(1, "本租户过期授权")
	other := newExpired(2, "其他租户过期授权")
	for _, row := range []*entity.SDWANTempGrant{own, other} {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("写入过期授权失败: %v", err)
		}
	}

	// 管理接口只能回收当前租户，不能影响其他租户数据。
	n, err := svc.ReclaimSDWANExpiredGrants(ctx, sdwanTestPrincipal(1))
	if err != nil {
		t.Fatalf("回收过期授权失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("期望回收 1 条，实际 %d", n)
	}
	var got entity.SDWANTempGrant
	if err := db.First(&got, "id = ?", own.ID).Error; err != nil {
		t.Fatalf("读取回收结果失败: %v", err)
	}
	if got.Status != "expired" || got.ReclaimedAt == nil {
		t.Fatalf("过期授权状态异常: %+v", got)
	}
	var untouched entity.SDWANTempGrant
	if err := db.First(&untouched, "id = ?", other.ID).Error; err != nil {
		t.Fatalf("读取其他租户授权失败: %v", err)
	}
	if untouched.Status != "active" {
		t.Fatalf("其他租户授权不应被回收: %+v", untouched)
	}

	// 全局回收供后台任务使用，仍可回收所有租户。
	n, err = svc.Policy.ReclaimExpired(ctx, time.Now())
	if err != nil {
		t.Fatalf("全局回收失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("全局回收期望 1 条，实际 %d", n)
	}
}

func TestSDWANEscapeGrantLimits(t *testing.T) {
	svc, _ := newSDWANPolicyCRUDTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)
	node := mustCreateSDWANNode(t, svc, p1, "SN-ESC-1")

	validTo := time.Now().Add(time.Hour)
	_, err := svc.CreateSDWANEscapeGrant(ctx, &SDWANEscapeGrantReq{ValidTo: &validTo}, p1)
	requireSDWANMessage(t, err, "必须指定节点")

	tooLong := time.Now().Add(25 * time.Hour)
	_, err = svc.CreateSDWANEscapeGrant(ctx, &SDWANEscapeGrantReq{NodeID: node.ID, ValidTo: &tooLong}, p1)
	if err == nil {
		t.Fatal("超过 24 小时的逃生授权应被拒绝")
	}

	grant, err := svc.CreateSDWANEscapeGrant(ctx, &SDWANEscapeGrantReq{
		NodeID:  node.ID,
		Reason:  "链路故障",
		ValidTo: &validTo,
	}, p1)
	if err != nil {
		t.Fatalf("创建逃生授权失败: %v", err)
	}
	if grant.Status != "active" || grant.Scope != policy.ScopeEscape {
		t.Fatalf("逃生授权字段异常: %+v", grant)
	}

	list, total, err := svc.ListSDWANEscapeGrants(ctx, &SDWANGrantQuery{Page: 1, PageSize: 10}, p1)
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("列出逃生授权失败: total=%d len=%d err=%v", total, len(list), err)
	}

	err = svc.RevokeSDWANEscapeGrant(ctx, grant.ID, p2)
	requireSDWANCode(t, err, errs.ErrGrantNotFound.Code)
	if err := svc.RevokeSDWANEscapeGrant(ctx, grant.ID, p1); err != nil {
		t.Fatalf("撤销逃生授权失败: %v", err)
	}
}
