package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/repository"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/ipam"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件覆盖 WS1-1b 虚拟网络/子网服务：
// 自动 CA、编码唯一、租户隔离、CIDR/网关校验、IP 分配保护、删除约束与软删除。

func newSDWANTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sdwan-network.db")
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	// Windows 下 SQLite 持有文件锁，不主动关闭会导致 TempDir 清理失败。
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(
		&entity.SDWANNetwork{},
		&entity.SDWANSubnet{},
		&entity.SDWANIPAllocation{},
		&entity.SDWANNode{},
		&entity.SDWANNodeNetwork{},
		&entity.SDWANCA{},
		&entity.SDWANCert{},
		&entity.SDWANConfigDelivery{},
		&entity.SDWANRoute{},
		&entity.SDWANPolicy{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	keyring, err := pki.NewKeyring("test-pki-secret")
	if err != nil {
		t.Fatalf("初始化测试密钥环失败: %v", err)
	}
	svc := &Service{
		Repo: &repository.Repo{DB: db},
		Cfg: &config.Config{
			SDWAN: config.SDWAN{PKISecret: "test-pki-secret"},
			JWT:   config.JWT{Secret: "test-jwt-secret"},
		},
		PKIKeyring: keyring,
		IPAM:       ipam.New(db),
	}
	return svc, db
}

func sdwanTestPrincipal(tenantID uint64) *principal.Info {
	return &principal.Info{TenantID: tenantID, UserID: 1000 + tenantID}
}

func requireSDWANCode(t *testing.T, err error, want int) {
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

func requireSDWANMessage(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误包含 %q，实际 nil", contains)
	}
	if !strings.Contains(err.Error(), contains) {
		t.Fatalf("期望错误包含 %q，实际: %v", contains, err)
	}
}

func sdwanCount(t *testing.T, db *gorm.DB, model any, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.Model(model).Where(query, args...).Count(&n).Error; err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	return n
}

func mustCreateSDWANNetwork(t *testing.T, svc *Service, p *principal.Info, req *SDWANNetworkReq) *entity.SDWANNetwork {
	t.Helper()
	net, err := svc.CreateSDWANNetwork(context.Background(), req, p)
	if err != nil {
		t.Fatalf("创建虚拟网络失败(code=%s): %v", req.Code, err)
	}
	return net
}

func simpleSDWANNetworkReq(name, code, cidr string) *SDWANNetworkReq {
	return &SDWANNetworkReq{Name: name, Code: code, CIDR: cidr, MTU: 1400}
}

func mustCreateSDWANSubnet(t *testing.T, svc *Service, p *principal.Info, networkID uint64, req *SDWANSubnetReq) *entity.SDWANSubnet {
	t.Helper()
	sub, err := svc.CreateSDWANSubnet(context.Background(), networkID, req, p)
	if err != nil {
		t.Fatalf("创建子网失败(cidr=%s): %v", req.CIDR, err)
	}
	return sub
}

func simpleSDWANSubnetReq(name, cidr string) *SDWANSubnetReq {
	return &SDWANSubnetReq{Name: name, CIDR: cidr}
}

func networkReqFrom(n *entity.SDWANNetwork) *SDWANNetworkReq {
	return &SDWANNetworkReq{
		Name:          n.Name,
		Code:          n.Code,
		Kind:          n.Kind,
		CIDR:          n.CIDR,
		DomainID:      n.DomainID,
		CAID:          n.CAID,
		DefaultAction: n.DefaultAction,
		RelayEnabled:  n.RelayEnabled,
		Lighthouse:    n.Lighthouse,
		MTU:           n.MTU,
		Status:        sdwanIntPtr(n.Status),
		Options:       n.Options,
	}
}

func subnetReqFrom(s *entity.SDWANSubnet) *SDWANSubnetReq {
	return &SDWANSubnetReq{
		Name:      s.Name,
		CIDR:      s.CIDR,
		Gateway:   s.Gateway,
		Vlan:      s.Vlan,
		Kind:      s.Kind,
		AllowInet: s.AllowInet,
		DNS:       s.DNS,
		Status:    sdwanIntPtr(s.Status),
		Published: s.Published,
	}
}

func TestSDWANNetworkCreateAutoCAAndDefaults(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	net := mustCreateSDWANNetwork(t, svc, p, &SDWANNetworkReq{
		Name:         "  生产网络  ",
		Code:         "prod-net",
		CIDR:         "10.10.0.0/24",
		RelayEnabled: true,
		Lighthouse:   true,
		MTU:          1400,
		Status:       sdwanIntPtr(1),
		Options:      `{"v":1}`,
	})

	if net.ID == 0 || net.TenantID != 1 {
		t.Fatalf("网络基础字段异常: %+v", net)
	}
	if net.Name != "生产网络" {
		t.Fatalf("名称未裁剪空格: %q", net.Name)
	}
	if net.CAID == 0 {
		t.Fatal("自动创建 CA 后 CAID 不应为 0")
	}
	if net.Kind != "business" {
		t.Fatalf("Kind 默认值应为 business，实际 %s", net.Kind)
	}
	if net.DefaultAction != "deny" {
		t.Fatalf("DefaultAction 默认值应为 deny，实际 %s", net.DefaultAction)
	}
	if net.CIDR != "10.10.0.0/24" || net.MTU != 1400 || net.Status != 1 {
		t.Fatalf("网络字段不符: %+v", net)
	}

	var ca entity.SDWANCA
	if err := db.Where("id = ? AND tenant_id = ?", net.CAID, 1).Take(&ca).Error; err != nil {
		t.Fatalf("网络 CA 未落库: %v", err)
	}
	if ca.NetworkID != net.ID || ca.Kind != "ecdsa" || ca.Status != "active" {
		t.Fatalf("CA 属性不符: network=%d kind=%s status=%s", ca.NetworkID, ca.Kind, ca.Status)
	}
	if ca.CertPEM == "" || ca.KeyEnc == "" || !ca.IsRoot {
		t.Fatal("CA 证书/私钥/根标记不完整")
	}

	got, err := svc.GetSDWANNetwork(ctx, net.ID, p)
	if err != nil {
		t.Fatalf("查询网络失败: %v", err)
	}
	if got.ID != net.ID || got.CAID != net.CAID {
		t.Fatalf("查询结果不符: %+v", got)
	}

	// 列表：默认分页、关键字、状态过滤。
	list, total, err := svc.ListSDWANNetworks(ctx, "prod", sdwanIntPtr(1), 0, 0, p)
	if err != nil {
		t.Fatalf("列表查询失败: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].ID != net.ID {
		t.Fatalf("关键字/状态过滤异常: total=%d len=%d", total, len(list))
	}
	if _, total, _ = svc.ListSDWANNetworks(ctx, "prod", sdwanIntPtr(0), 1, 20, p); total != 0 {
		t.Fatalf("status=0 不应命中启用网络: %d", total)
	}
	if _, total, _ = svc.ListSDWANNetworks(ctx, "prod", nil, 1, 20, p); total != 1 {
		t.Fatalf("status=nil 应表示不过滤: %d", total)
	}
	if _, total, _ = svc.ListSDWANNetworks(ctx, "missing", nil, 1, 20, p); total != 0 {
		t.Fatalf("关键字无匹配应为 0: %d", total)
	}

	// 跨租户不可见。
	_, err = svc.GetSDWANNetwork(ctx, net.ID, sdwanTestPrincipal(2))
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)
}

func TestSDWANNetworkDuplicateCodeRollsBackCA(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)
	ctx := context.Background()

	mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("网络一", "dup-net", "10.11.0.0/24"))
	caBefore := sdwanCount(t, db, &entity.SDWANCA{}, "tenant_id = ?", 1)
	if caBefore != 1 {
		t.Fatalf("首个网络应创建 1 个 CA，实际 %d", caBefore)
	}

	_, err := svc.CreateSDWANNetwork(ctx, simpleSDWANNetworkReq("重复", "dup-net", "10.12.0.0/24"), p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "已存在")
	if n := sdwanCount(t, db, &entity.SDWANNetwork{}, "code = ?", "dup-net"); n != 1 {
		t.Fatalf("重复创建不应落库，实际网络数 %d", n)
	}
	if n := sdwanCount(t, db, &entity.SDWANCA{}, "tenant_id = ?", 1); n != caBefore {
		t.Fatalf("重复创建失败后 CA 应回滚，期望 %d 实际 %d", caBefore, n)
	}

	// 跨租户同编码：数据库唯一键兜底，且事务内新建的 CA 必须回滚。
	_, err = svc.CreateSDWANNetwork(ctx, simpleSDWANNetworkReq("他租户", "dup-net", "10.13.0.0/24"), p2)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	if n := sdwanCount(t, db, &entity.SDWANNetwork{}, "tenant_id = ?", 2); n != 0 {
		t.Fatalf("跨租户重复编码不应落库: %d", n)
	}
	if n := sdwanCount(t, db, &entity.SDWANCA{}, "tenant_id = ?", 2); n != 0 {
		t.Fatalf("跨租户重复编码时 CA 应回滚: %d", n)
	}
}

func TestSDWANNetworkTenantIsolation(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)
	ctx := context.Background()

	net := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("隔离网络", "iso-net", "10.14.0.0/24"))
	sub := mustCreateSDWANSubnet(t, svc, p1, net.ID, simpleSDWANSubnetReq("隔离子网", "10.14.0.0/26"))

	_, err := svc.GetSDWANNetwork(ctx, net.ID, p2)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)

	upd := networkReqFrom(net)
	upd.Name = "越权修改"
	_, err = svc.UpdateSDWANNetwork(ctx, net.ID, upd, p2)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)

	err = svc.DeleteSDWANNetwork(ctx, net.ID, p2)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)

	list, total, err := svc.ListSDWANNetworks(ctx, "", nil, 1, 20, p2)
	if err != nil {
		t.Fatalf("跨租户列表不应报错: %v", err)
	}
	if total != 0 || len(list) != 0 {
		t.Fatalf("跨租户列表不应返回数据: total=%d", total)
	}

	subUpd := subnetReqFrom(sub)
	subUpd.Name = "越权子网"
	_, err = svc.UpdateSDWANSubnet(ctx, net.ID, sub.ID, subUpd, p2)
	requireSDWANCode(t, err, errs.ErrSubnetNotFound.Code)
	err = svc.DeleteSDWANSubnet(ctx, net.ID, sub.ID, p2)
	requireSDWANCode(t, err, errs.ErrSubnetNotFound.Code)

	_, err = svc.ListSDWANSubnets(ctx, net.ID, p2)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)
	_, err = svc.CreateSDWANSubnet(ctx, net.ID, simpleSDWANSubnetReq("越权", "10.14.0.64/26"), p2)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)

	// 原租户数据不受影响。
	if _, err := svc.GetSDWANNetwork(ctx, net.ID, p1); err != nil {
		t.Fatalf("跨租户操作不应影响原数据: %v", err)
	}
}

func TestSDWANNetworkCIDRValidation(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)
	ctx := context.Background()

	netA := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("A", "net-a", "10.20.0.0/24"))

	overlaps := []string{"10.20.0.0/24", "10.20.0.128/25", "10.20.0.0/16"}
	for _, cidr := range overlaps {
		_, err := svc.CreateSDWANNetwork(ctx, simpleSDWANNetworkReq("重叠", "overlap-net", cidr), p1)
		requireSDWANCode(t, err, errs.ErrBadRequest.Code)
		requireSDWANMessage(t, err, "重叠")
	}

	netB := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("B", "net-b", "10.20.1.0/24"))
	// 不同租户允许相同网段。
	mustCreateSDWANNetwork(t, svc, p2, simpleSDWANNetworkReq("T2", "t2-net", "10.20.0.0/24"))

	badCIDRs := []string{"10.20.0.0/7", "10.20.0.0/31", "2001:db8::/32", "not-a-cidr"}
	for _, cidr := range badCIDRs {
		_, err := svc.CreateSDWANNetwork(ctx, simpleSDWANNetworkReq("非法", "bad-cidr-net", cidr), p1)
		requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	}
	for _, code := range []string{"BadCode", "1abc", "a", "-abc"} {
		_, err := svc.CreateSDWANNetwork(ctx, simpleSDWANNetworkReq("非法编码", code, "10.21.0.0/24"), p1)
		requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	}

	// 更新：编码不可变。
	upd := networkReqFrom(netA)
	upd.Code = "net-a2"
	_, err := svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "不可修改")

	// 更新：与同租户其它网络重叠。
	upd = networkReqFrom(netA)
	upd.CIDR = netB.CIDR
	_, err = svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "重叠")

	// 更新：合法网段。
	upd = networkReqFrom(netA)
	upd.CIDR = "10.20.2.0/24"
	updated, err := svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	if err != nil {
		t.Fatalf("合法网段更新失败: %v", err)
	}
	if updated.CIDR != "10.20.2.0/24" {
		t.Fatalf("更新后网段不符: %s", updated.CIDR)
	}

	// 其余字段校验。
	upd = networkReqFrom(updated)
	upd.MTU = 100
	_, err = svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)

	upd = networkReqFrom(updated)
	upd.Status = sdwanIntPtr(2)
	_, err = svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)

	upd = networkReqFrom(updated)
	upd.DefaultAction = "drop"
	_, err = svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)

	upd = networkReqFrom(updated)
	upd.Kind = "unknown"
	_, err = svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)

	// 不能引用其它租户的 CA。
	t2net := mustCreateSDWANNetwork(t, svc, p2, simpleSDWANNetworkReq("T2CA", "t2-ca-net", "10.30.0.0/24"))
	upd = networkReqFrom(updated)
	upd.CAID = t2net.CAID
	_, err = svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "CA")

	// CAID=0 保持原 CA。
	upd = networkReqFrom(updated)
	upd.CAID = 0
	kept, err := svc.UpdateSDWANNetwork(ctx, netA.ID, upd, p1)
	if err != nil {
		t.Fatalf("CAID=0 更新失败: %v", err)
	}
	if kept.CAID != updated.CAID {
		t.Fatalf("CAID=0 应保持原 CA: %d != %d", kept.CAID, updated.CAID)
	}
}

func TestSDWANNetworkAndSubnetStatusSemantics(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	// 省略 status 创建 → 默认启用（修复"建网络即停用"导致节点无法入网的缺陷）。
	netDefault := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("默认启用", "st-default", "10.40.0.0/24"))
	if netDefault.Status != 1 {
		t.Fatalf("省略 status 创建网络应默认启用，实际 %d", netDefault.Status)
	}

	// 显式 0 → 停用。
	netOff := mustCreateSDWANNetwork(t, svc, p, &SDWANNetworkReq{
		Name: "显式停用", Code: "st-off", CIDR: "10.41.0.0/24", Status: sdwanIntPtr(0),
	})
	if netOff.Status != 0 {
		t.Fatalf("显式 status=0 应停用，实际 %d", netOff.Status)
	}

	// 更新时省略 status → 保持原状态（停用的网络不会被更新误启用）。
	upd := networkReqFrom(netOff)
	upd.Status = nil
	kept, err := svc.UpdateSDWANNetwork(ctx, netOff.ID, upd, p)
	if err != nil {
		t.Fatalf("更新网络失败: %v", err)
	}
	if kept.Status != 0 {
		t.Fatalf("更新省略 status 应保持停用，实际 %d", kept.Status)
	}

	// 显式 1 → 启用；再次省略更新仍保持启用。
	upd.Status = sdwanIntPtr(1)
	kept, err = svc.UpdateSDWANNetwork(ctx, netOff.ID, upd, p)
	if err != nil {
		t.Fatalf("启用网络失败: %v", err)
	}
	if kept.Status != 1 {
		t.Fatalf("显式 status=1 应启用，实际 %d", kept.Status)
	}
	upd.Status = nil
	kept, err = svc.UpdateSDWANNetwork(ctx, netOff.ID, upd, p)
	if err != nil {
		t.Fatalf("再次更新网络失败: %v", err)
	}
	if kept.Status != 1 {
		t.Fatalf("更新省略 status 应保持启用，实际 %d", kept.Status)
	}

	// 子网同一语义。
	sub := mustCreateSDWANSubnet(t, svc, p, netDefault.ID, simpleSDWANSubnetReq("子网默认", "10.40.0.128/25"))
	if sub.Status != 1 {
		t.Fatalf("省略 status 创建子网应默认启用，实际 %d", sub.Status)
	}
	subOff := mustCreateSDWANSubnet(t, svc, p, netDefault.ID, &SDWANSubnetReq{
		Name: "子网停用", CIDR: "10.40.0.64/26", Status: sdwanIntPtr(0),
	})
	if subOff.Status != 0 {
		t.Fatalf("显式 status=0 子网应停用，实际 %d", subOff.Status)
	}
	subUpd := subnetReqFrom(subOff)
	subUpd.Status = nil
	subKept, err := svc.UpdateSDWANSubnet(ctx, netDefault.ID, subOff.ID, subUpd, p)
	if err != nil {
		t.Fatalf("更新子网失败: %v", err)
	}
	if subKept.Status != 0 {
		t.Fatalf("更新省略 status 应保持子网停用，实际 %d", subKept.Status)
	}
	subUpd.Status = sdwanIntPtr(1)
	subKept, err = svc.UpdateSDWANSubnet(ctx, netDefault.ID, subOff.ID, subUpd, p)
	if err != nil {
		t.Fatalf("启用子网失败: %v", err)
	}
	if subKept.Status != 1 {
		t.Fatalf("显式 status=1 子网应启用，实际 %d", subKept.Status)
	}
}

func TestSDWANSubnetDefaultsAndValidation(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("子网网络", "sub-net", "10.10.0.0/16"))

	sub1 := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("默认网关", "10.10.1.0/24"))
	if sub1.Gateway != "10.10.1.1" {
		t.Fatalf("默认网关应为第一个可用主机，实际 %s", sub1.Gateway)
	}
	if sub1.Kind != "virtual" || sub1.NetworkID != net.ID || sub1.TenantID != 1 {
		t.Fatalf("子网默认字段异常: %+v", sub1)
	}

	sub2 := mustCreateSDWANSubnet(t, svc, p, net.ID, &SDWANSubnetReq{
		Name:      "显式网关",
		CIDR:      "10.10.2.0/24",
		Gateway:   "10.10.2.254",
		Vlan:      100,
		Kind:      "local",
		AllowInet: true,
		DNS:       "223.5.5.5",
		Status:    sdwanIntPtr(1),
		Published: true,
	})
	if sub2.Gateway != "10.10.2.254" || sub2.Vlan != 100 || !sub2.AllowInet || !sub2.Published {
		t.Fatalf("显式字段未保存: %+v", sub2)
	}

	badGateway := []*SDWANSubnetReq{
		{Name: "网络地址", CIDR: "10.10.3.0/24", Gateway: "10.10.3.0", Status: sdwanIntPtr(1)},
		{Name: "广播地址", CIDR: "10.10.4.0/24", Gateway: "10.10.4.255", Status: sdwanIntPtr(1)},
		{Name: "子网外", CIDR: "10.10.5.0/24", Gateway: "10.10.6.1", Status: sdwanIntPtr(1)},
		{Name: "非法地址", CIDR: "10.10.7.0/24", Gateway: "abc", Status: sdwanIntPtr(1)},
	}
	for _, req := range badGateway {
		_, err := svc.CreateSDWANSubnet(ctx, net.ID, req, p)
		requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	}

	outside := []string{"10.20.0.0/24", "10.0.0.0/8", "10.10.0.0/31"}
	for _, cidr := range outside {
		_, err := svc.CreateSDWANSubnet(ctx, net.ID, simpleSDWANSubnetReq("越界", cidr), p)
		requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	}

	for _, cidr := range []string{"10.10.1.0/25", "10.10.1.64/26"} {
		_, err := svc.CreateSDWANSubnet(ctx, net.ID, simpleSDWANSubnetReq("重叠", cidr), p)
		requireSDWANCode(t, err, errs.ErrSubnetOverlap.Code)
	}

	boundary := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("边界", "10.10.6.0/25"))

	// 其它字段校验。
	_, err := svc.CreateSDWANSubnet(ctx, net.ID, &SDWANSubnetReq{Name: "VLAN", CIDR: "10.10.8.0/24", Vlan: 4095, Status: sdwanIntPtr(1)}, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	_, err = svc.CreateSDWANSubnet(ctx, net.ID, &SDWANSubnetReq{Name: "类型", CIDR: "10.10.9.0/24", Kind: "bogus", Status: sdwanIntPtr(1)}, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	_, err = svc.CreateSDWANSubnet(ctx, net.ID, &SDWANSubnetReq{Name: "状态", CIDR: "10.10.10.0/24", Status: sdwanIntPtr(2)}, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)

	list, err := svc.ListSDWANSubnets(ctx, net.ID, p)
	if err != nil {
		t.Fatalf("子网列表失败: %v", err)
	}
	if len(list) != 3 || list[0].ID != sub1.ID || list[1].ID != sub2.ID || list[2].ID != boundary.ID {
		t.Fatalf("子网列表数量/顺序异常: %d", len(list))
	}

	// 更新子网：networkID 必须匹配。
	subUpd := subnetReqFrom(sub1)
	subUpd.Gateway = "10.10.1.10"
	updated, err := svc.UpdateSDWANSubnet(ctx, net.ID, sub1.ID, subUpd, p)
	if err != nil {
		t.Fatalf("更新子网失败: %v", err)
	}
	if updated.Gateway != "10.10.1.10" {
		t.Fatalf("网关更新未生效: %s", updated.Gateway)
	}
	_, err = svc.UpdateSDWANSubnet(ctx, net.ID+9999, sub1.ID, subUpd, p)
	requireSDWANCode(t, err, errs.ErrSubnetNotFound.Code)

	// 更新 CIDR 不得与其它子网重叠（排除自身）。
	subUpd = subnetReqFrom(updated)
	subUpd.CIDR = "10.10.2.0/24"
	subUpd.Gateway = ""
	_, err = svc.UpdateSDWANSubnet(ctx, net.ID, sub1.ID, subUpd, p)
	requireSDWANCode(t, err, errs.ErrSubnetOverlap.Code)

	// 子网必须属于同租户网络。
	_, err = svc.CreateSDWANSubnet(ctx, net.ID+9999, simpleSDWANSubnetReq("无网络", "10.10.11.0/24"), p)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)
}

func TestSDWANSubnetActiveAllocationGuards(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("分配网络", "alloc-net", "10.50.0.0/16"))
	subA := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("已分配", "10.50.1.0/24"))
	subB := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("已预留", "10.50.3.0/24"))

	now := time.Now()
	allocA := &entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:    1,
		NetworkID:   net.ID,
		SubnetID:    subA.ID,
		NodeID:      8001,
		IP:          "10.50.1.10",
		Status:      "allocated",
		AllocatedAt: now,
	}
	allocB := &entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:    1,
		NetworkID:   net.ID,
		SubnetID:    subB.ID,
		NodeID:      8002,
		IP:          "10.50.3.10",
		Status:      "reserved",
		AllocatedAt: now,
	}
	if err := db.Create(allocA).Error; err != nil {
		t.Fatalf("写入分配记录失败: %v", err)
	}
	if err := db.Create(allocB).Error; err != nil {
		t.Fatalf("写入预留记录失败: %v", err)
	}

	// allocated 阻止改网段与删除。
	upd := subnetReqFrom(subA)
	upd.CIDR = "10.50.2.0/24"
	upd.Gateway = ""
	_, err := svc.UpdateSDWANSubnet(ctx, net.ID, subA.ID, upd, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "不能修改网段")

	// 不改网段仍然可以更新。
	upd = subnetReqFrom(subA)
	upd.Name = "改名"
	if _, err := svc.UpdateSDWANSubnet(ctx, net.ID, subA.ID, upd, p); err != nil {
		t.Fatalf("不改网段时应允许更新: %v", err)
	}

	err = svc.DeleteSDWANSubnet(ctx, net.ID, subA.ID, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "无法删除")

	// reserved 同样阻止删除与改网段。
	updB := subnetReqFrom(subB)
	updB.CIDR = "10.50.4.0/24"
	updB.Gateway = ""
	_, err = svc.UpdateSDWANSubnet(ctx, net.ID, subB.ID, updB, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	err = svc.DeleteSDWANSubnet(ctx, net.ID, subB.ID, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)

	// 释放后可修改、可删除。
	if err := db.Model(&entity.SDWANIPAllocation{}).Where("id = ?", allocA.ID).
		Update("status", "released").Error; err != nil {
		t.Fatalf("释放 IP 失败: %v", err)
	}
	upd = subnetReqFrom(subA)
	upd.CIDR = "10.50.2.0/24"
	upd.Gateway = ""
	updated, err := svc.UpdateSDWANSubnet(ctx, net.ID, subA.ID, upd, p)
	if err != nil {
		t.Fatalf("释放后应允许修改网段: %v", err)
	}
	if updated.CIDR != "10.50.2.0/24" {
		t.Fatalf("网段未更新: %s", updated.CIDR)
	}
	if err := svc.DeleteSDWANSubnet(ctx, net.ID, subA.ID, p); err != nil {
		t.Fatalf("释放后应允许删除: %v", err)
	}
	if err := db.Model(&entity.SDWANIPAllocation{}).Where("id = ?", allocB.ID).
		Update("status", "released").Error; err != nil {
		t.Fatalf("释放预留 IP 失败: %v", err)
	}
	if err := svc.DeleteSDWANSubnet(ctx, net.ID, subB.ID, p); err != nil {
		t.Fatalf("释放预留后应允许删除: %v", err)
	}

	list, err := svc.ListSDWANSubnets(ctx, net.ID, p)
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("已删除子网不应出现在列表: %d", len(list))
	}
}

func TestSDWANNetworkDeleteGuardsAndSoftDelete(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	// 存在子网时禁止删除。
	netA := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("A", "del-net-a", "10.70.0.0/24"))
	subA := mustCreateSDWANSubnet(t, svc, p, netA.ID, simpleSDWANSubnetReq("A子网", "10.70.0.0/26"))
	err := svc.DeleteSDWANNetwork(ctx, netA.ID, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "请先删除")

	if err := svc.DeleteSDWANSubnet(ctx, netA.ID, subA.ID, p); err != nil {
		t.Fatalf("删除子网失败: %v", err)
	}
	if err := svc.DeleteSDWANNetwork(ctx, netA.ID, p); err != nil {
		t.Fatalf("删除网络失败: %v", err)
	}
	_, err = svc.GetSDWANNetwork(ctx, netA.ID, p)
	requireSDWANCode(t, err, errs.ErrNetworkNotFound.Code)

	var raw entity.SDWANNetwork
	if err := db.Unscoped().Where("id = ?", netA.ID).Take(&raw).Error; err != nil {
		t.Fatalf("软删除记录应仍存在: %v", err)
	}
	if raw.Deleted == 0 {
		t.Fatal("网络应为软删除（deleted 非 0）")
	}
	if _, total, _ := svc.ListSDWANNetworks(ctx, "del-net-a", nil, 1, 20, p); total != 0 {
		t.Fatalf("软删除网络不应出现在列表: %d", total)
	}

	// 存在节点绑定时禁止删除。
	netB := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("B", "del-net-b", "10.71.0.0/24"))
	bindingB := &entity.SDWANNodeNetwork{
		Base:      entity.Base{ID: id.Next()},
		TenantID:  1,
		NodeID:    9001,
		NetworkID: netB.ID,
		Status:    "active",
	}
	if err := db.Create(bindingB).Error; err != nil {
		t.Fatalf("写入节点网络绑定失败: %v", err)
	}
	err = svc.DeleteSDWANNetwork(ctx, netB.ID, p)
	requireSDWANCode(t, err, errs.ErrNetworkHasNodes.Code)
	if err := db.Where("id = ?", bindingB.ID).Delete(&entity.SDWANNodeNetwork{}).Error; err != nil {
		t.Fatalf("删除绑定失败: %v", err)
	}
	if err := svc.DeleteSDWANNetwork(ctx, netB.ID, p); err != nil {
		t.Fatalf("解除绑定后应允许删除: %v", err)
	}

	// 子网被节点引用时禁止删除子网。
	netC := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("C", "del-net-c", "10.72.0.0/24"))
	subC := mustCreateSDWANSubnet(t, svc, p, netC.ID, simpleSDWANSubnetReq("C子网", "10.72.0.0/26"))
	bindingC := &entity.SDWANNodeNetwork{
		Base:      entity.Base{ID: id.Next()},
		TenantID:  1,
		NodeID:    9002,
		NetworkID: netC.ID,
		SubnetID:  subC.ID,
		Status:    "active",
	}
	if err := db.Create(bindingC).Error; err != nil {
		t.Fatalf("写入子网绑定失败: %v", err)
	}
	err = svc.DeleteSDWANSubnet(ctx, netC.ID, subC.ID, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "节点")
	if err := db.Where("id = ?", bindingC.ID).Delete(&entity.SDWANNodeNetwork{}).Error; err != nil {
		t.Fatalf("删除子网绑定失败: %v", err)
	}
	if err := svc.DeleteSDWANSubnet(ctx, netC.ID, subC.ID, p); err != nil {
		t.Fatalf("解除引用后应允许删除子网: %v", err)
	}
}

func TestSDWANNetworkExplicitCA(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	net1 := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("一", "ca-net-1", "10.90.0.0/24"))

	req2 := simpleSDWANNetworkReq("二", "ca-net-2", "10.91.0.0/24")
	req2.CAID = net1.CAID
	net2 := mustCreateSDWANNetwork(t, svc, p, req2)
	if net2.CAID != net1.CAID {
		t.Fatalf("指定 CA 未生效: %d != %d", net2.CAID, net1.CAID)
	}
	if n := sdwanCount(t, db, &entity.SDWANCA{}, "tenant_id = ?", 1); n != 1 {
		t.Fatalf("复用 CA 不应新增 CA 记录: %d", n)
	}

	req3 := simpleSDWANNetworkReq("三", "ca-net-3", "10.92.0.0/24")
	req3.CAID = 99999999
	_, err := svc.CreateSDWANNetwork(ctx, req3, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	requireSDWANMessage(t, err, "CA")

	upd := networkReqFrom(net2)
	upd.CAID = 99999999
	_, err = svc.UpdateSDWANNetwork(ctx, net2.ID, upd, p)
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	kept, err := svc.GetSDWANNetwork(ctx, net2.ID, p)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if kept.CAID != net1.CAID {
		t.Fatalf("非法 CA 更新不应改变原值: %d", kept.CAID)
	}
}

func TestSDWANNetworkPagination(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	seed := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("种子", "net-00", "10.100.0.0/16"))
	for i := 1; i <= 24; i++ {
		req := simpleSDWANNetworkReq(fmt.Sprintf("网络%d", i), fmt.Sprintf("net-%02d", i),
			fmt.Sprintf("10.%d.0.0/16", 100+i))
		req.CAID = seed.CAID
		mustCreateSDWANNetwork(t, svc, p, req)
	}

	list, total, err := svc.ListSDWANNetworks(ctx, "", nil, 0, 0, p)
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if total != 25 || len(list) != 20 {
		t.Fatalf("默认分页应为 20/25，实际 len=%d total=%d", len(list), total)
	}
	if list[0].Code != "net-24" {
		t.Fatalf("应按 id 倒序，首条为 %s", list[0].Code)
	}

	list, total, err = svc.ListSDWANNetworks(ctx, "", nil, 2, 0, p)
	if err != nil {
		t.Fatalf("第二页失败: %v", err)
	}
	if total != 25 || len(list) != 5 {
		t.Fatalf("第二页应为 5 条，实际 len=%d total=%d", len(list), total)
	}

	list, _, err = svc.ListSDWANNetworks(ctx, "", nil, 1, 500, p)
	if err != nil {
		t.Fatalf("大页失败: %v", err)
	}
	if len(list) != 25 {
		t.Fatalf("pageSize 应被限制为 200 且返回全部 25 条，实际 %d", len(list))
	}

	// 关键字命中 net-10 ~ net-19。
	if _, total, _ = svc.ListSDWANNetworks(ctx, "net-1", nil, 1, 20, p); total != 10 {
		t.Fatalf("关键字 net-1 应命中 10 条，实际 %d", total)
	}
	if _, total, _ = svc.ListSDWANNetworks(ctx, "", sdwanIntPtr(0), 1, 20, p); total != 0 {
		t.Fatalf("status=0 不应命中，实际 %d", total)
	}
}

// TestSDWANServiceRequiresRuntime 未注入运行时单例时应返回明确错误而不是 panic。
func TestSDWANServiceRequiresRuntime(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	svc.PKIKeyring = nil
	svc.IPAM = nil
	p := sdwanTestPrincipal(1)

	_, err := svc.CreateSDWANNetwork(context.Background(), simpleSDWANNetworkReq("未初始化", "no-runtime", "10.83.0.0/24"), p)
	requireSDWANCode(t, err, errs.ErrInternal.Code)
	requireSDWANMessage(t, err, "未初始化")
}
