package policy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// testNow 固定为周三 10:30，ABAC 的星期/时间窗用例依赖它。
var testNow = time.Date(2026, 3, 4, 10, 30, 0, 0, time.UTC)

func requireErrCode(t *testing.T, err error, want int) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误码 %d，实际 nil", want)
	}
	var ae *errs.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("期望 AppError(%d)，实际 %T: %v", want, err, err)
	}
	if ae.Code != want {
		t.Fatalf("期望错误码 %d，实际 %d: %v", want, ae.Code, err)
	}
}

// memEngine 构造只读快照的引擎，用于纯内存决策用例。
func memEngine(t *testing.T, snap *snapshot) *Engine {
	t.Helper()
	return memEngineAt(t, snap, testNow)
}

// memEngineAt 构造固定时钟的只读引擎，用于依赖决策时间的用例。
func memEngineAt(t *testing.T, snap *snapshot, now time.Time) *Engine {
	t.Helper()
	e := New(nil, WithClock(func() time.Time { return now }))
	if snap != nil {
		e.snap.Store(snap)
	}
	return e
}

func policyEntity(id uint64, priority int, action string, mutate func(*entity.SDWANPolicy)) entity.SDWANPolicy {
	p := entity.SDWANPolicy{
		Base:     entity.Base{ID: id},
		TenantID: 1,
		Name:     fmt.Sprintf("policy-%d", id),
		Kind:     KindACL,
		Action:   action,
		Priority: priority,
		Enabled:  true,
	}
	if mutate != nil {
		mutate(&p)
	}
	return p
}

func networkEntity(id, tenantID uint64, status int, action string) entity.SDWANNetwork {
	return entity.SDWANNetwork{
		Base:          entity.Base{ID: id},
		TenantID:      tenantID,
		Name:          fmt.Sprintf("net-%d", id),
		Code:          fmt.Sprintf("net-%d", id),
		Status:        status,
		DefaultAction: action,
	}
}

func mustAddr(t *testing.T, text string) netip.Addr {
	t.Helper()
	a, err := netip.ParseAddr(text)
	if err != nil {
		t.Fatalf("地址非法 %q: %v", text, err)
	}
	return a
}

// TestPriorityAndDenyWins 验证优先级分组与同组内 deny-wins（指标 26/29）。
func TestPriorityAndDenyWins(t *testing.T) {
	policies := []entity.SDWANPolicy{
		policyEntity(1, 10, ActionAllow, func(p *entity.SDWANPolicy) { p.DstCIDR = "10.0.0.0/24" }),
		policyEntity(2, 10, ActionDeny, func(p *entity.SDWANPolicy) { p.DstCIDR = "10.0.0.0/24" }),
		policyEntity(3, 5, ActionAllow, func(p *entity.SDWANPolicy) { p.DstCIDR = "10.0.1.0/24" }),
		policyEntity(4, 10, ActionDeny, func(p *entity.SDWANPolicy) { p.DstCIDR = "10.0.1.0/24" }),
	}
	e := memEngine(t, buildSnapshot(testNow, policies, nil, nil, nil, nil))

	d := e.Decide(Request{TenantID: 1, DstIP: mustAddr(t, "10.0.0.9")})
	if d.Allow || d.PolicyID != 2 {
		t.Fatalf("同优先级 deny 应胜出: %+v", d)
	}
	d = e.Decide(Request{TenantID: 1, DstIP: mustAddr(t, "10.0.1.9")})
	if !d.Allow || d.PolicyID != 3 {
		t.Fatalf("低优先级号应优先命中: %+v", d)
	}
}

// TestACLProtocolAndPorts 验证协议/端口匹配以及网络默认拒绝回退（指标 26/30）。
func TestACLProtocolAndPorts(t *testing.T) {
	policies := []entity.SDWANPolicy{
		policyEntity(1, 10, ActionAllow, func(p *entity.SDWANPolicy) {
			p.DstCIDR = "10.0.0.0/24"
			p.Protocol = "tcp"
			p.Ports = "8000-9000"
		}),
	}
	networks := []entity.SDWANNetwork{networkEntity(100, 1, 1, DefaultDeny)}
	e := memEngine(t, buildSnapshot(testNow, policies, nil, networks, nil, nil))

	if d := e.Decide(Request{
		TenantID: 1, NetworkID: 100, Protocol: "tcp", DstPort: 8080,
		DstIP: mustAddr(t, "10.0.0.9"),
	}); !d.Allow || d.PolicyID != 1 {
		t.Fatalf("tcp/8080 应命中放行策略: %+v", d)
	}

	cases := []Request{
		{TenantID: 1, NetworkID: 100, Protocol: "udp", DstPort: 8080, DstIP: mustAddr(t, "10.0.0.9")},
		{TenantID: 1, NetworkID: 100, Protocol: "tcp", DstPort: 22, DstIP: mustAddr(t, "10.0.0.9")},
		{TenantID: 1, NetworkID: 100, Protocol: "tcp", DstPort: 0, DstIP: mustAddr(t, "10.0.0.9")},
		{TenantID: 1, NetworkID: 100, Protocol: "tcp", DstPort: 8080, DstIP: mustAddr(t, "10.0.1.5")},
	}
	for _, req := range cases {
		if d := e.Decide(req); d.Allow || d.PolicyID != 0 {
			t.Fatalf("未命中策略应回退网络默认拒绝: %+v", d)
		}
	}
}

// TestABACSubject 验证 ABAC/CBAC 主体条件（指标 28）。
func TestABACSubject(t *testing.T) {
	subject := fmt.Sprintf(
		`{"roles":["ops"],"tags":{"env":"prod"},"locations":["dc1"],"weekdays":[%d],"timeFrom":"09:00","timeTo":"18:00"}`,
		int(testNow.Weekday()),
	)
	policies := []entity.SDWANPolicy{
		policyEntity(1, 10, ActionAllow, func(p *entity.SDWANPolicy) {
			p.Kind = KindABAC
			p.Subject = subject
		}),
		policyEntity(2, 100, ActionDeny, nil),
	}
	snap := buildSnapshot(testNow, policies, nil, nil, nil, nil)
	e := memEngine(t, snap)

	ok := &Subject{
		NodeID:   3,
		TenantID: 1,
		Roles:    []string{"ops", "viewer"},
		Tags:     map[string]string{"ENV": "prod"}, // 键大小写不敏感
		Location: "DC1",
	}
	if d := e.Decide(Request{TenantID: 1, Subject: ok}); !d.Allow || d.PolicyID != 1 {
		t.Fatalf("满足全部主体条件应放行: %+v", d)
	}

	rejected := []*Subject{
		{NodeID: 3, TenantID: 1, Roles: []string{"dev"}, Tags: ok.Tags, Location: "DC1"},
		{NodeID: 3, TenantID: 1, Roles: ok.Roles, Location: "DC1"},
		{NodeID: 3, TenantID: 1, Roles: ok.Roles, Tags: ok.Tags, Location: "dc2"},
	}
	for i, sub := range rejected {
		if d := e.Decide(Request{TenantID: 1, Subject: sub}); d.Allow || d.PolicyID != 2 {
			t.Fatalf("用例 %d 应被兜底拒绝: %+v", i, d)
		}
	}

	// 时间窗与星期必须由引擎注入的时钟决定。
	timeCases := []struct {
		name string
		now  time.Time
	}{
		{"时间窗外", time.Date(2026, 3, 4, 20, 0, 0, 0, time.UTC)},
		{"周末", time.Date(2026, 3, 7, 10, 30, 0, 0, time.UTC)},
	}
	for _, tc := range timeCases {
		if d := memEngineAt(t, snap, tc.now).Decide(Request{TenantID: 1, Subject: ok}); d.Allow || d.PolicyID != 2 {
			t.Fatalf("%s 应被兜底拒绝: %+v", tc.name, d)
		}
	}

	// 请求主体携带的时间不得覆盖引擎时钟（安全回归）。
	forged := *ok
	forged.Now = testNow
	if d := memEngineAt(t, snap, timeCases[0].now).Decide(Request{TenantID: 1, Subject: &forged}); d.Allow || d.PolicyID != 2 {
		t.Fatalf("主体时间不得覆盖引擎时钟: %+v", d)
	}

	if d := e.Decide(Request{TenantID: 1}); d.Allow || d.PolicyID != 2 {
		t.Fatalf("缺少主体应按不匹配处理: %+v", d)
	}
}

// TestEscapeGrantCompileRequiresNode 验证 NodeID=0 的逃生授权编译失败，
// 不得退化成租户级 allow-all，且该租户按 fail-closed 拒绝（指标 47）。
func TestEscapeGrantCompileRequiresNode(t *testing.T) {
	policies := []entity.SDWANPolicy{policyEntity(1, 10, ActionAllow, nil)}
	escapes := []entity.SDWANEscapeGrant{
		{
			Base: entity.Base{ID: 960}, TenantID: 1, NodeID: 0,
			ValidFrom: testNow.Add(-time.Minute), ValidTo: testNow.Add(time.Hour), Status: "active",
		},
	}
	snap := buildSnapshot(testNow, policies, nil, nil, nil, escapes)

	ts := snap.tenants[1]
	if ts == nil {
		t.Fatal("租户 1 应存在")
	}
	if len(ts.escapes) != 0 {
		t.Fatalf("未绑定节点的逃生授权不得被编译: %+v", ts.escapes)
	}
	if len(ts.broken) == 0 || !strings.Contains(ts.broken[0], "逃生授权必须绑定节点") {
		t.Fatalf("应产生逃生授权节点校验错误: %v", ts.broken)
	}
	if d := memEngine(t, snap).Decide(Request{TenantID: 1}); d.Allow {
		t.Fatalf("编译失败租户必须 fail-closed: %+v", d)
	}

	// 其它授权类型不受影响：临时授权仍允许 NodeID=0。
	grants := []entity.SDWANTempGrant{
		{
			Base: entity.Base{ID: 961}, TenantID: 2, NodeID: 0,
			ValidFrom: testNow.Add(-time.Minute), ValidTo: testNow.Add(time.Hour), Status: "active",
		},
	}
	if _, err := compileGrant(grants[0], false); err != nil {
		t.Fatalf("临时授权不应要求绑定节点: %v", err)
	}
}

// TestDomainDefaults 验证安全域默认动作与零信任（指标 25/30）。
func TestDomainDefaults(t *testing.T) {
	domains := []entity.SDWANSecurityDomain{
		{Base: entity.Base{ID: 500}, TenantID: 1, Code: "trust", DefaultAction: DefaultAllow},
		{Base: entity.Base{ID: 501}, TenantID: 1, Code: "untrust", DefaultAction: DefaultDeny},
		{Base: entity.Base{ID: 502}, TenantID: 1, Code: "zero", DefaultAction: DefaultAllow, ZeroTrust: true},
	}
	e := memEngine(t, buildSnapshot(testNow, nil, domains, nil, nil, nil))

	if d := e.Decide(Request{TenantID: 1, DstDomainID: 500}); !d.Allow {
		t.Fatalf("允许域应放行: %+v", d)
	}
	if d := e.Decide(Request{TenantID: 1, DstDomainID: 501}); d.Allow {
		t.Fatalf("拒绝域应拒绝: %+v", d)
	}
	if d := e.Decide(Request{TenantID: 1, DstDomainID: 502}); d.Allow {
		t.Fatalf("零信任域必须拒绝: %+v", d)
	}
	if d := e.Decide(Request{TenantID: 1, DstDomainID: 599}); d.Allow {
		t.Fatalf("未知目的域应拒绝: %+v", d)
	}
	if d := e.Decide(Request{TenantID: 1, SrcDomainID: 501}); d.Allow {
		t.Fatalf("未知目的域时回退源域默认拒绝: %+v", d)
	}
}

// TestCrossTenantAndObserver 验证跨租户拒绝与决策观察者（指标 37）。
func TestCrossTenantAndObserver(t *testing.T) {
	var seen int
	e := New(nil,
		WithClock(func() time.Time { return testNow }),
		WithObserver(ObserverFunc(func(req *Request, d Decision) { seen++ })),
	)
	e.snap.Store(buildSnapshot(testNow, []entity.SDWANPolicy{policyEntity(1, 10, ActionAllow, nil)}, nil, nil, nil, nil))

	d := e.Decide(Request{TenantID: 2, Subject: &Subject{TenantID: 1}})
	if d.Allow || !d.CrossTenant {
		t.Fatalf("跨租户访问必须被拒绝并标记: %+v", d)
	}
	if d := e.Decide(Request{TenantID: 99}); d.Allow {
		t.Fatalf("未知租户应拒绝: %+v", d)
	}
	if seen != 2 {
		t.Fatalf("观察者应记录每次决策，实际 %d", seen)
	}
}

// TestDisabledNetworkAndBrokenPolicy 验证禁用网络与编译失败的 fail-closed（指标 37）。
func TestDisabledNetworkAndBrokenPolicy(t *testing.T) {
	networks := []entity.SDWANNetwork{networkEntity(100, 1, 0, DefaultAllow)}
	e := memEngine(t, buildSnapshot(testNow, nil, nil, networks, nil, nil))
	if d := e.Decide(Request{TenantID: 1, NetworkID: 100}); d.Allow {
		t.Fatalf("禁用网络应拒绝: %+v", d)
	}

	policies := []entity.SDWANPolicy{
		policyEntity(1, 10, "bogus", nil), // 动作非法，租户 1 整体 fail-closed
		policyEntity(2, 10, ActionAllow, func(p *entity.SDWANPolicy) {
			p.TenantID = 2
			p.DstCIDR = "10.0.0.0/24"
		}),
	}
	e = memEngine(t, buildSnapshot(testNow, policies, nil, nil, nil, nil))
	if d := e.Decide(Request{TenantID: 1, DstIP: mustAddr(t, "10.0.0.9")}); d.Allow {
		t.Fatalf("编译失败租户必须 fail-closed: %+v", d)
	}
	if len(e.Warnings()) == 0 {
		t.Fatal("编译失败应产生告警")
	}
	if d := e.Decide(Request{TenantID: 2, DstIP: mustAddr(t, "10.0.0.9")}); !d.Allow || d.PolicyID != 2 {
		t.Fatalf("其他租户不应受污染: %+v", d)
	}
}

// TestEscapeAndTempGrants 验证逃生授权与临时授权的优先级和有效期（指标 24/31/47）。
func TestEscapeAndTempGrants(t *testing.T) {
	policies := []entity.SDWANPolicy{policyEntity(1, 1, ActionDeny, nil)}
	grants := []entity.SDWANTempGrant{
		{
			Base: entity.Base{ID: 900}, TenantID: 1, Name: "temp-ssh",
			DstCIDR: "10.0.0.0/24", Protocol: "tcp", Ports: "22",
			ValidFrom: testNow.Add(-time.Minute), ValidTo: testNow.Add(time.Hour), Status: "active",
		},
		{
			Base: entity.Base{ID: 901}, TenantID: 1, Name: "temp-expired",
			DstCIDR: "10.0.0.0/24", Protocol: "tcp", Ports: "22",
			ValidFrom: testNow.Add(-time.Hour), ValidTo: testNow.Add(-time.Minute), Status: "active",
		},
	}
	escapes := []entity.SDWANEscapeGrant{
		{
			Base: entity.Base{ID: 950}, TenantID: 1, NodeID: 7,
			ValidFrom: testNow.Add(-time.Minute), ValidTo: testNow.Add(time.Hour), Status: "active",
		},
	}
	snap := buildSnapshot(testNow, policies, nil, nil, grants, escapes)
	e := memEngine(t, snap)

	if d := e.Decide(Request{TenantID: 1, SrcNodeID: 7}); !d.Allow || d.GrantID != 950 {
		t.Fatalf("逃生授权应优先于拒绝策略: %+v", d)
	}
	if d := e.Decide(Request{
		TenantID: 1, SrcNodeID: 8, Protocol: "tcp", DstPort: 22,
		DstIP: mustAddr(t, "10.0.0.9"),
	}); !d.Allow || d.GrantID != 900 {
		t.Fatalf("临时授权应放行: %+v", d)
	}
	mismatch := []Request{
		{TenantID: 1, SrcNodeID: 8, Protocol: "udp", DstPort: 22, DstIP: mustAddr(t, "10.0.0.9")},
		{TenantID: 1, SrcNodeID: 8, Protocol: "tcp", DstPort: 23, DstIP: mustAddr(t, "10.0.0.9")},
		{TenantID: 1, SrcNodeID: 8, Protocol: "tcp", DstPort: 22, DstIP: mustAddr(t, "10.0.1.9")},
	}
	for i, req := range mismatch {
		if d := e.Decide(req); d.Allow {
			t.Fatalf("用例 %d 不应命中授权: %+v", i, d)
		}
	}

	onlyExpired := buildSnapshot(testNow, policies, nil, nil, grants[1:], nil)
	if d := memEngine(t, onlyExpired).Decide(Request{
		TenantID: 1, Protocol: "tcp", DstPort: 22, DstIP: mustAddr(t, "10.0.0.9"),
	}); d.Allow {
		t.Fatalf("过期授权不得放行: %+v", d)
	}
}

// TestParseHelpers 覆盖解析与归一化边界。
func TestParseHelpers(t *testing.T) {
	prefixes, err := parsePrefixList("10.0.0.0/24, 192.0.2.1")
	if err != nil || len(prefixes) != 2 {
		t.Fatalf("解析地址列表失败: %v %v", prefixes, err)
	}
	if prefixes[0].String() != "10.0.0.0/24" || prefixes[1].String() != "192.0.2.1/32" {
		t.Fatalf("地址段未规范化: %v", prefixes)
	}
	for _, any := range []string{"", "any", "*", "ANY"} {
		if got, err := parsePrefixList(any); err != nil || got != nil {
			t.Fatalf("%q 应表示不限制: %v %v", any, got, err)
		}
	}
	for _, bad := range []string{"10.0.0.0/33", "10.0.0.256"} {
		if _, err := parsePrefixList(bad); err == nil {
			t.Fatalf("%q 应解析失败", bad)
		}
	}

	ports, err := parsePortList("80,443,8000-9000")
	if err != nil || len(ports) != 3 {
		t.Fatalf("解析端口列表失败: %v %v", ports, err)
	}
	if ports[2].lo != 8000 || ports[2].hi != 9000 {
		t.Fatalf("端口范围异常: %+v", ports[2])
	}
	for _, bad := range []string{"9000-8000", "abc", "70000"} {
		if _, err := parsePortList(bad); err == nil {
			t.Fatalf("%q 应解析失败", bad)
		}
	}

	clockCases := map[string]int{"24:00": 1439, "08:30": 510, "8": 480, "0:00": 0}
	for text, want := range clockCases {
		if got, err := parseClock(text); err != nil || got != want {
			t.Fatalf("parseClock(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, bad := range []string{"", "25:00", "10:60", "x"} {
		if _, err := parseClock(bad); err == nil {
			t.Fatalf("parseClock(%q) 应失败", bad)
		}
	}

	if c, err := parseSubject(""); err != nil || c != nil {
		t.Fatalf("空主体应为 nil: %v %v", c, err)
	}
	if c, err := parseSubject("{}"); err != nil || c != nil {
		t.Fatalf("空对象应为 nil: %v %v", c, err)
	}
	if _, err := parseSubject("{bad"); err == nil {
		t.Fatal("非法 JSON 应失败")
	}
	c, err := parseSubject(`{"role":" Admin ","location":"DC1","weekdays":[1,7,9],"timeFrom":"22:00","timeTo":"02:00"}`)
	if err != nil {
		t.Fatalf("解析主体失败: %v", err)
	}
	if _, ok := c.roles["admin"]; !ok {
		t.Fatalf("角色未归一化: %v", c.roles)
	}
	if _, ok := c.locations["dc1"]; !ok {
		t.Fatalf("位置未归一化: %v", c.locations)
	}
	if len(c.weekdays) != 2 {
		t.Fatalf("非法星期应被丢弃: %v", c.weekdays)
	}
	if !c.hasWindow || c.timeFrom != 22*60 || c.timeTo != 2*60 {
		t.Fatalf("时间窗解析异常: %+v", c)
	}

	protoCases := map[string]string{"": "", "any": "", "6": "tcp", "17": "udp", "1": "icmp", "TCP": "tcp", "47": "47"}
	for in, want := range protoCases {
		if got := normalizeProto(in); got != want {
			t.Fatalf("normalizeProto(%q) = %q, want %q", in, got, want)
		}
	}

	ids, err := parseIDList("1,2,3")
	if err != nil || len(ids) != 3 || ids[2] != 3 {
		t.Fatalf("解析 ID 列表失败: %v %v", ids, err)
	}
	if ids, err := parseIDList("0"); err != nil || ids != nil {
		t.Fatalf("0 应表示不限制: %v %v", ids, err)
	}
	if _, err := parseIDList("x"); err == nil {
		t.Fatal("非法 ID 应失败")
	}
}

// TestDecidePerformance 验证万级策略下 P99 决策延迟（指标 29）。
func TestDecidePerformance(t *testing.T) {
	policies := make([]entity.SDWANPolicy, 0, 10000)
	for i := 0; i < 10000; i++ {
		policies = append(policies, entity.SDWANPolicy{
			Base:     entity.Base{ID: uint64(i + 1)},
			TenantID: 1,
			Name:     fmt.Sprintf("p-%d", i),
			Kind:     KindACL,
			DstCIDR:  fmt.Sprintf("10.%d.%d.0/24", i/256, i%256),
			Action:   ActionDeny,
			Priority: i,
			Enabled:  true,
		})
	}
	domains := []entity.SDWANSecurityDomain{
		{Base: entity.Base{ID: 1}, TenantID: 1, Code: "default", DefaultAction: DefaultDeny},
	}
	snap := buildSnapshot(testNow, policies, domains, nil, nil, nil)
	e := memEngine(t, snap)
	if e.RuleCount() != 10000 {
		t.Fatalf("规则数异常: %d", e.RuleCount())
	}

	req := Request{TenantID: 1, DstDomainID: 1, DstIP: mustAddr(t, "192.0.2.1")}
	if d := e.Decide(req); d.Allow {
		t.Fatalf("未命中任何规则应默认拒绝: %+v", d)
	}

	const rounds = 500
	spent := make([]time.Duration, 0, rounds)
	for i := 0; i < rounds; i++ {
		start := time.Now()
		e.Decide(req)
		spent = append(spent, time.Since(start))
	}
	sort.Slice(spent, func(i, j int) bool { return spent[i] < spent[j] })
	p99 := spent[len(spent)*99/100]
	if p99 >= 5*time.Millisecond {
		t.Fatalf("万级策略 P99 决策延迟超限: %v", p99)
	}
	t.Logf("万级策略决策 P50=%v P99=%v", spent[len(spent)/2], p99)
}

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.db")
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(
		&entity.SDWANPolicy{},
		&entity.SDWANSecurityDomain{},
		&entity.SDWANNetwork{},
		&entity.SDWANTempGrant{},
		&entity.SDWANEscapeGrant{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return db
}

// TestEngineWithDatabase 覆盖指纹刷新、授权创建/回收/撤销与逃生授权（指标 26/31/47）。
func TestEngineWithDatabase(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	now := testNow

	if err := db.Create(&entity.SDWANNetwork{
		Base: entity.Base{ID: 100}, TenantID: 1, Name: "net-100", Code: "net-100",
		Status: 1, DefaultAction: DefaultDeny,
	}).Error; err != nil {
		t.Fatalf("写入网络失败: %v", err)
	}
	allow := entity.SDWANPolicy{
		Base: entity.Base{ID: 1}, TenantID: 1, Name: "ssh", Kind: KindACL,
		DstCIDR: "10.10.0.0/24", Protocol: "tcp", Ports: "22",
		Action: ActionAllow, Priority: 10, Enabled: true,
	}
	if err := db.Create(&allow).Error; err != nil {
		t.Fatalf("写入策略失败: %v", err)
	}

	e := New(db, WithClock(func() time.Time { return now }))
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload 失败: %v", err)
	}
	if !e.Ready() || e.Version() != 1 || e.RuleCount() != 1 {
		t.Fatalf("快照状态异常: ready=%v version=%d rules=%d", e.Ready(), e.Version(), e.RuleCount())
	}

	ssh := Request{
		TenantID: 1, NetworkID: 100, Protocol: "tcp", DstPort: 22,
		DstIP: mustAddr(t, "10.10.0.9"),
	}
	if d := e.Decide(ssh); !d.Allow || d.PolicyID != 1 {
		t.Fatalf("放行策略未命中: %+v", d)
	}

	if changed, err := e.refresh(ctx, false); err != nil || changed {
		t.Fatalf("指纹不变时不应重编译: changed=%v err=%v", changed, err)
	}

	denyAll := entity.SDWANPolicy{
		Base: entity.Base{ID: 2}, TenantID: 1, Name: "deny-all", Kind: KindACL,
		Action: ActionDeny, Priority: 1, Enabled: true,
	}
	if err := db.Create(&denyAll).Error; err != nil {
		t.Fatalf("写入拒绝策略失败: %v", err)
	}
	changed, err := e.refresh(ctx, false)
	if err != nil || !changed {
		t.Fatalf("新增策略应触发重编译: changed=%v err=%v", changed, err)
	}
	if e.Version() != 2 {
		t.Fatalf("快照版本应递增: %d", e.Version())
	}
	if d := e.Decide(ssh); d.Allow {
		t.Fatalf("高优先级拒绝策略应生效: %+v", d)
	}

	// 临时授权：有效期边界。
	if _, err := e.CreateTempGrant(ctx, GrantSpec{
		TenantID: 1, Protocol: "tcp", Ports: "22", ValidTo: now.Add(30 * time.Second),
	}); err == nil {
		t.Fatal("不足 1 分钟的授权应被拒绝")
	} else {
		requireErrCode(t, err, errs.ErrBadRequest.Code)
	}
	if _, err := e.CreateTempGrant(ctx, GrantSpec{
		TenantID: 1, Protocol: "tcp",
		ValidFrom: now.Add(-2 * time.Hour), ValidTo: now.Add(-time.Hour),
	}); err == nil {
		t.Fatal("已过期的授权应被拒绝")
	} else {
		requireErrCode(t, err, errs.ErrBadRequest.Code)
	}

	temp, err := e.CreateTempGrant(ctx, GrantSpec{
		TenantID: 1, Name: "temp-ssh", DstCIDR: "10.20.0.0/24",
		Protocol: "tcp", Ports: "22", Reason: "临时排障", ApprovedBy: 9,
		ValidTo: now.Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("创建临时授权失败: %v", err)
	}
	if temp.Status != "active" || !temp.ValidFrom.Equal(now) || temp.Scope != ScopePolicy {
		t.Fatalf("临时授权属性异常: %+v", temp)
	}
	tempReq := Request{
		TenantID: 1, NetworkID: 100, Protocol: "tcp", DstPort: 22,
		DstIP: mustAddr(t, "10.20.0.7"),
	}
	if d := e.Decide(tempReq); !d.Allow || d.GrantID != temp.ID {
		t.Fatalf("临时授权未生效: %+v", d)
	}

	reclaimed, err := e.ReclaimExpired(ctx, now.Add(11*time.Minute))
	if err != nil {
		t.Fatalf("回收过期授权失败: %v", err)
	}
	if reclaimed < 1 {
		t.Fatalf("应回收至少 1 条授权，实际 %d", reclaimed)
	}
	if d := e.Decide(tempReq); d.Allow || d.GrantID == temp.ID {
		t.Fatalf("已回收授权不得继续放行: %+v", d)
	}

	// 逃生授权：必须指定节点，且有效期不超过 24 小时。
	if _, err := e.CreateEscapeGrant(ctx, GrantSpec{TenantID: 1, ValidTo: now.Add(time.Hour)}); err == nil {
		t.Fatal("逃生授权必须指定节点")
	} else {
		requireErrCode(t, err, errs.ErrBadRequest.Code)
	}
	if _, err := e.CreateEscapeGrant(ctx, GrantSpec{
		TenantID: 1, NodeID: 7, ValidTo: now.Add(25 * time.Hour),
	}); err == nil {
		t.Fatal("逃生授权不得超过 24 小时")
	} else {
		requireErrCode(t, err, errs.ErrBadRequest.Code)
	}

	if err := db.Model(&entity.SDWANNetwork{}).Where("id = ?", 100).Update("status", 0).Error; err != nil {
		t.Fatalf("禁用网络失败: %v", err)
	}
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload 失败: %v", err)
	}
	if d := e.Decide(ssh); d.Allow || d.Reason != "虚拟网络已禁用" {
		t.Fatalf("禁用网络应拒绝: %+v", d)
	}

	escape, err := e.CreateEscapeGrant(ctx, GrantSpec{
		TenantID: 1, NodeID: 7, Reason: "主控失效逃生", ValidTo: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("创建逃生授权失败: %v", err)
	}
	if escape.Scope != ScopeEscape || escape.Status != "active" {
		t.Fatalf("逃生授权属性异常: %+v", escape)
	}
	if d := e.Decide(Request{
		TenantID: 1, NetworkID: 100, SrcNodeID: 7, Protocol: "tcp", DstPort: 22,
	}); !d.Allow || d.GrantID != escape.ID {
		t.Fatalf("逃生授权应绕过禁用网络: %+v", d)
	}
	if d := e.Decide(Request{
		TenantID: 1, NetworkID: 100, SrcNodeID: 8, Protocol: "tcp", DstPort: 22,
	}); d.Allow {
		t.Fatalf("非授权节点仍应拒绝: %+v", d)
	}

	// 撤销：租户不匹配按不存在处理，重复撤销幂等。
	grantB, err := e.CreateTempGrant(ctx, GrantSpec{
		TenantID: 1, DstCIDR: "10.30.0.0/24", Protocol: "tcp", Ports: "22",
		ValidTo: now.Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("创建临时授权失败: %v", err)
	}
	if err := e.RevokeTempGrant(ctx, 2, grantB.ID); err == nil {
		t.Fatal("跨租户撤销应被视为不存在")
	} else {
		requireErrCode(t, err, errs.ErrGrantNotFound.Code)
	}
	if err := e.RevokeTempGrant(ctx, 1, grantB.ID); err != nil {
		t.Fatalf("撤销失败: %v", err)
	}
	if d := e.Decide(Request{
		TenantID: 1, NetworkID: 100, Protocol: "tcp", DstPort: 22,
		DstIP: mustAddr(t, "10.30.0.5"),
	}); d.Allow {
		t.Fatalf("撤销后不得继续放行: %+v", d)
	}
	if err := e.RevokeTempGrant(ctx, 1, grantB.ID); err != nil {
		t.Fatalf("重复撤销应幂等: %v", err)
	}

	if err := e.RevokeEscapeGrant(ctx, 1, escape.ID); err != nil {
		t.Fatalf("撤销逃生授权失败: %v", err)
	}
	if d := e.Decide(Request{
		TenantID: 1, NetworkID: 100, SrcNodeID: 7, Protocol: "tcp", DstPort: 22,
	}); d.Allow {
		t.Fatalf("撤销逃生授权后应恢复拒绝: %+v", d)
	}
}
