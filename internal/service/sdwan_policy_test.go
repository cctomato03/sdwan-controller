package service

import (
	"context"
	"net/netip"
	"testing"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
)

// 本文件覆盖 1f-A：策略引擎接入服务层（写后刷新、nil 引擎安全、观察者回调）。

// newSDWANPolicyTestService 在通用测试服务基础上补齐策略引擎所需的表。
func newSDWANPolicyTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	svc, db := newSDWANTestService(t)
	if err := db.AutoMigrate(
		&entity.SDWANPolicy{},
		&entity.SDWANSecurityDomain{},
		&entity.SDWANTempGrant{},
		&entity.SDWANEscapeGrant{},
	); err != nil {
		t.Fatalf("建策略表失败: %v", err)
	}
	return svc, db
}

func TestSDWANPolicyReloadAfterNetworkWrites(t *testing.T) {
	svc, db := newSDWANPolicyTestService(t)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	svc.Policy = policy.New(db)
	if err := svc.Policy.Reload(ctx); err != nil {
		t.Fatalf("初始加载策略快照失败: %v", err)
	}
	v1 := svc.Policy.Version()
	if v1 != 1 {
		t.Fatalf("初始快照版本应为 1，实际 %d", v1)
	}
	f1 := svc.Policy.Fingerprint()

	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("策略网络", "policy-net", "10.200.0.0/24"))
	if v := svc.Policy.Version(); v <= v1 {
		t.Fatalf("创建网络后应刷新快照：版本 %d 未大于 %d", v, v1)
	}
	if f := svc.Policy.Fingerprint(); f == f1 {
		t.Fatal("创建网络后指纹应变化")
	}
	v2 := svc.Policy.Version()

	upd := networkReqFrom(net)
	upd.Name = "策略网络改名"
	if _, err := svc.UpdateSDWANNetwork(ctx, net.ID, upd, p); err != nil {
		t.Fatalf("更新网络失败: %v", err)
	}
	if v := svc.Policy.Version(); v <= v2 {
		t.Fatalf("更新网络后应刷新快照：版本 %d 未大于 %d", v, v2)
	}
	v3 := svc.Policy.Version()

	if err := svc.DeleteSDWANNetwork(ctx, net.ID, p); err != nil {
		t.Fatalf("删除网络失败: %v", err)
	}
	if v := svc.Policy.Version(); v <= v3 {
		t.Fatalf("删除网络后应刷新快照：版本 %d 未大于 %d", v, v3)
	}
}

func TestSDWANPolicyNilEngineSafe(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	// 不设置 svc.Policy，模拟未启用 SDWAN 策略引擎的部署/测试。
	net, err := svc.CreateSDWANNetwork(context.Background(),
		simpleSDWANNetworkReq("无引擎", "no-engine-net", "10.201.0.0/24"), sdwanTestPrincipal(1))
	if err != nil {
		t.Fatalf("nil 引擎时创建网络不应失败: %v", err)
	}
	if net == nil || net.ID == 0 {
		t.Fatalf("nil 引擎时应正常返回网络: %+v", net)
	}
}

func TestSDWANPolicyObserverInvoked(t *testing.T) {
	svc, db := newSDWANPolicyTestService(t)
	ctx := context.Background()

	var got []policy.Decision
	eng := policy.New(db, policy.WithObserver(policy.ObserverFunc(func(req *policy.Request, d policy.Decision) {
		got = append(got, d)
	})))
	svc.Policy = eng
	if err := eng.Reload(ctx); err != nil {
		t.Fatalf("加载策略快照失败: %v", err)
	}

	d := eng.Decide(policy.Request{
		TenantID:  1,
		SrcNodeID: 10,
		DstNodeID: 20,
		SrcIP:     netip.MustParseAddr("10.0.0.1"),
		DstIP:     netip.MustParseAddr("10.0.0.2"),
	})
	if d.Allow {
		t.Fatalf("未配置策略时默认应拒绝（fail-closed），实际: %+v", d)
	}
	if len(got) != 1 {
		t.Fatalf("观察者应被调用一次，实际 %d", len(got))
	}
	if got[0].Allow {
		t.Fatalf("观察者收到的决策应为拒绝，实际: %+v", got[0])
	}
}
