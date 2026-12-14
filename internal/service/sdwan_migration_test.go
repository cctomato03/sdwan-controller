package service

import (
	"context"
	"testing"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// TestSDWANMigrationFlow 验证业务迁移：目标接管、回执校验、回切（指标 48）。
func TestSDWANMigrationFlow(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	network := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("迁移网络", "mig-net", "10.66.0.0/24"))
	src := mustCreateSDWANNode(t, svc, p, "SN-MIG-SRC")
	dst := mustCreateSDWANNode(t, svc, p, "SN-MIG-DST")
	srcBinding := mustSeedSDWANConfigBinding(t, db, 1, src.ID, network.ID, "10.66.0.3", "member")
	// 目标节点必须已有 Agent 令牌（已入网）
	if err := db.Create(&entity.SDWANNodeToken{
		Base:     entity.Base{ID: id.Next(), CreateTime: time.Now()},
		TenantID: 1, NodeID: dst.ID, Name: "dst", TokenHash: "hash-mig", Status: "active",
	}).Error; err != nil {
		t.Fatal(err)
	}

	m, err := svc.CreateSDWANMigration(ctx, &SDWANMigrationReq{
		NetworkID: network.ID, NodeID: src.ID, ToNodeID: dst.ID,
	}, p)
	if err != nil {
		t.Fatalf("创建迁移失败: %v", err)
	}
	if m.Status != "running" || m.Step != "switch" {
		t.Fatalf("迁移初始状态不正确: %+v", m)
	}
	var srcAfter, dstAfter entity.SDWANNodeNetwork
	if err := db.Where("id = ?", srcBinding.ID).Take(&srcAfter).Error; err != nil {
		t.Fatal(err)
	}
	if srcAfter.Status != "leaving" {
		t.Fatalf("源绑定应为 leaving，实际 %s", srcAfter.Status)
	}
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", 1, dst.ID, network.ID).Take(&dstAfter).Error; err != nil {
		t.Fatalf("目标绑定未创建: %v", err)
	}
	if dstAfter.Status != "active" || dstAfter.VirtualIP != "10.66.0.3" || dstAfter.Role != "member" {
		t.Fatalf("目标绑定字段不正确: %+v", dstAfter)
	}
	var certs int64
	db.Model(&entity.SDWANCert{}).Where("tenant_id = ? AND node_id = ? AND network_id = ? AND kind = ? AND status = ?",
		1, dst.ID, network.ID, pki.KindNebula, "issued").Count(&certs)
	if certs == 0 {
		t.Fatal("目标节点未签发数据面证书")
	}

	// 未回执时校验应提示等待
	if _, err := svc.VerifySDWANMigration(ctx, m.ID, p); err == nil {
		t.Fatal("目标未回执时不应校验通过")
	}
	now := time.Now()
	if err := db.Create(&entity.SDWANConfigDelivery{
		BaseLite: entity.BaseLite{ID: id.Next(), CreateTime: now},
		TenantID: 1, NodeID: dst.ID, NetworkID: network.ID, Version: dstAfter.ConfigVersion,
		Kind: "network", Payload: "{}", Status: "acked", AckedAt: &now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	done, err := svc.VerifySDWANMigration(ctx, m.ID, p)
	if err != nil {
		t.Fatalf("校验迁移失败: %v", err)
	}
	if done.Status != "done" || done.Step != "verified" {
		t.Fatalf("迁移完成状态不正确: %+v", done)
	}
	db.Where("id = ?", srcBinding.ID).Take(&srcAfter)
	if srcAfter.Status != "left" {
		t.Fatalf("校验通过后源绑定应为 left，实际 %s", srcAfter.Status)
	}

	rolled, err := svc.RollbackSDWANMigration(ctx, m.ID, p)
	if err != nil {
		t.Fatalf("回切失败: %v", err)
	}
	if rolled.Status != "rolledback" {
		t.Fatalf("回切状态不正确: %+v", rolled)
	}
	db.Where("id = ?", srcBinding.ID).Take(&srcAfter)
	if srcAfter.Status != "active" {
		t.Fatalf("回切后源绑定应恢复 active，实际 %s", srcAfter.Status)
	}
	var dstCount int64
	db.Model(&entity.SDWANNodeNetwork{}).Where("tenant_id = ? AND node_id = ? AND network_id = ? AND status = ?",
		1, dst.ID, network.ID, "active").Count(&dstCount)
	if dstCount != 0 {
		t.Fatal("回切后目标绑定不应仍为 active")
	}

	// 源/目标相同、目标非 relay 等参数校验
	if _, err := svc.CreateSDWANMigration(ctx, &SDWANMigrationReq{NetworkID: network.ID, NodeID: src.ID, ToNodeID: src.ID}, p); err == nil {
		t.Fatal("源与目标相同应被拒绝")
	}
}
