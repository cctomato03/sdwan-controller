package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// setupSDWANRoleFixture 构建「已审批的 member 节点」场景。
func setupSDWANRoleFixture(t *testing.T, sn, cidr string, lighthouse bool) (*Service, *gorm.DB, *entity.SDWANNetwork, *entity.SDWANNode) {
	t.Helper()
	svc, db := newSDWANNodeTestService(t)
	p := sdwanTestPrincipal(1)
	code := "r" + strings.ToLower(strings.ReplaceAll(sn, "_", "-"))
	req := simpleSDWANNetworkReq("role-net-"+sn, code, cidr)
	req.DefaultAction = "allow"
	req.Lighthouse = lighthouse
	net := mustCreateSDWANNetwork(t, svc, p, req)
	mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("role-sub-"+sn, cidr))
	node := mustCreateSDWANNode(t, svc, p, sn)
	mustSeedSDWANEnrollment(t, db, p.TenantID, node.ID, sn)
	mustBindSDWANNode(t, db, p.TenantID, node.ID, net.ID, firstHostIP(cidr), "joining")
	if _, err := svc.ApproveSDWANNode(context.Background(), node.ID, &SDWANApproveNodeReq{
		NetworkIDs:   []uint64{net.ID},
		Role:         "member",
		LifetimeDays: 30,
	}, p); err != nil {
		t.Fatalf("审批节点失败: %v", err)
	}
	return svc, db, net, node
}

func mustLoadSDWANBinding(t *testing.T, db *gorm.DB, tenantID, nodeID, networkID uint64) entity.SDWANNodeNetwork {
	t.Helper()
	var b entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).Take(&b).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}
	return b
}

func TestSetSDWANNodeNetworkRolePromotesToLighthouse(t *testing.T) {
	svc, db, net, node := setupSDWANRoleFixture(t, "ROLE-LH", "10.94.0.0/24", true)
	p := sdwanTestPrincipal(1)
	before := mustLoadSDWANBinding(t, db, p.TenantID, node.ID, net.ID)

	if err := svc.SetSDWANNodeNetworkRole(context.Background(), node.ID, net.ID, "lighthouse", p); err != nil {
		t.Fatalf("提升灯塔失败: %v", err)
	}
	after := mustLoadSDWANBinding(t, db, p.TenantID, node.ID, net.ID)
	if after.Role != "lighthouse" {
		t.Fatalf("角色未更新: %s", after.Role)
	}
	if after.ConfigVersion != before.ConfigVersion+1 {
		t.Fatalf("config_version 应加一: %d -> %d", before.ConfigVersion, after.ConfigVersion)
	}

	// 幂等：重复设置同一角色不再递增版本。
	if err := svc.SetSDWANNodeNetworkRole(context.Background(), node.ID, net.ID, "lighthouse", p); err != nil {
		t.Fatalf("幂等设置失败: %v", err)
	}
	again := mustLoadSDWANBinding(t, db, p.TenantID, node.ID, net.ID)
	if again.ConfigVersion != after.ConfigVersion {
		t.Fatalf("幂等设置不应递增 config_version: %d -> %d", after.ConfigVersion, again.ConfigVersion)
	}
}

func TestSetSDWANNodeNetworkRoleRejectsInvalid(t *testing.T) {
	svc, _, net, node := setupSDWANRoleFixture(t, "ROLE-BAD", "10.95.0.0/24", true)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	if err := svc.SetSDWANNodeNetworkRole(ctx, node.ID, net.ID, "admin", p); err == nil {
		t.Fatal("非法角色应被拒绝")
	}
	if err := svc.SetSDWANNodeNetworkRole(ctx, node.ID, 999999, "member", p); !errors.Is(err, errs.ErrNetworkNotFound) {
		t.Fatalf("不存在的网络应返回 70001，实际 %v", err)
	}
	if err := svc.SetSDWANNodeNetworkRole(ctx, 999999, net.ID, "member", p); !errors.Is(err, errs.ErrNodeNotFound) {
		t.Fatalf("不存在的节点应返回 70101，实际 %v", err)
	}
}

func TestSetSDWANNodeNetworkRoleRequiresLighthouseNetwork(t *testing.T) {
	svc, _, net, node := setupSDWANRoleFixture(t, "ROLE-NOLH", "10.96.0.0/24", false)
	p := sdwanTestPrincipal(1)
	err := svc.SetSDWANNodeNetworkRole(context.Background(), node.ID, net.ID, "lighthouse", p)
	if err == nil {
		t.Fatal("网络未启用灯塔能力时不应允许设为灯塔")
	}
}

func TestSetSDWANNodeNetworkRoleUnboundNode(t *testing.T) {
	svc, db, net, _ := setupSDWANRoleFixture(t, "ROLE-UNB", "10.97.0.0/24", true)
	p := sdwanTestPrincipal(1)
	other := mustCreateSDWANNode(t, svc, p, "ROLE-UNB-2")
	mustSeedSDWANEnrollment(t, db, p.TenantID, other.ID, other.SN)

	err := svc.SetSDWANNodeNetworkRole(context.Background(), other.ID, net.ID, "member", p)
	if !errors.Is(err, errs.ErrNodeNetworkNotFound) {
		t.Fatalf("未加入网络的节点应返回 70109，实际 %v", err)
	}
}

func TestSetSDWANNodeNetworkRoleConfigCompiles(t *testing.T) {
	// 端到端性质：member 节点在提升为灯塔后自身配置可编译（am_lighthouse=true），
	// 这验证角色变更确实进入了配置编译链路。
	svc, _, net, node := setupSDWANRoleFixture(t, "ROLE-COMPILE", "10.98.0.0/24", true)
	p := sdwanTestPrincipal(1)
	ctx := context.Background()

	if err := svc.SetSDWANNodeNetworkRole(ctx, node.ID, net.ID, "lighthouse", p); err != nil {
		t.Fatalf("提升灯塔失败: %v", err)
	}
	bundle := mustCompileSDWANConfig(t, svc, p, node.ID, net.ID)
	if !strings.Contains(bundle.Payload, "am_lighthouse: true") {
		t.Fatalf("提升后配置应标记为灯塔，实际 payload:\n%s", bundle.Payload)
	}
}
