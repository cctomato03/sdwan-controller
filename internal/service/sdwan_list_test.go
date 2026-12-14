package service

import (
	"context"
	"testing"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件覆盖 1e-B 新增的只读列表服务：
// 证书列表与配置下发记录的租户隔离、条件过滤与分页。

func mustSeedSDWANCert(t *testing.T, svc *Service, row *entity.SDWANCert) {
	t.Helper()
	if row.ID == 0 {
		row.ID = id.Next()
	}
	if row.CreateTime.IsZero() {
		row.CreateTime = time.Now()
	}
	if err := svc.Repo.DB.Create(row).Error; err != nil {
		t.Fatalf("写入测试证书失败(serial=%s): %v", row.Serial, err)
	}
}

func mustSeedSDWANConfigDelivery(t *testing.T, svc *Service, row *entity.SDWANConfigDelivery) {
	t.Helper()
	if row.ID == 0 {
		row.ID = id.Next()
	}
	if err := svc.Repo.DB.Create(row).Error; err != nil {
		t.Fatalf("写入测试下发记录失败: %v", err)
	}
}

func TestSDWANListCertsFiltersAndTenantIsolation(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	rows := []*entity.SDWANCert{
		{TenantID: 1, NodeID: 11, NetworkID: 21, Kind: "nebula", Status: "issued", Serial: "s-1", Subject: "node-alpha", Fingerprint: "fp-1"},
		{TenantID: 1, NodeID: 12, NetworkID: 22, Kind: "mgmt", Status: "revoked", Serial: "s-2", Subject: "node-beta", Fingerprint: "fp-2"},
		{TenantID: 1, NodeID: 11, NetworkID: 21, Kind: "mgmt", Status: "issued", Serial: "s-3", Subject: "node-gamma", Fingerprint: "fp-3"},
		{TenantID: 2, NodeID: 11, NetworkID: 21, Kind: "nebula", Status: "issued", Serial: "s-4", Subject: "node-alpha", Fingerprint: "fp-4"},
	}
	for _, row := range rows {
		mustSeedSDWANCert(t, svc, row)
	}
	p1 := sdwanTestPrincipal(1)

	list, total, err := svc.ListSDWANCerts(context.Background(), &SDWANCertQuery{Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("查询证书列表失败: %v", err)
	}
	if total != 3 || len(list) != 3 {
		t.Fatalf("期望本租户 3 条证书，实际 total=%d len=%d", total, len(list))
	}
	for _, row := range list {
		if row.TenantID != 1 {
			t.Fatalf("出现跨租户证书: tenant=%d serial=%s", row.TenantID, row.Serial)
		}
	}

	list, total, err = svc.ListSDWANCerts(context.Background(), &SDWANCertQuery{NodeID: 11, Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("按节点过滤失败: %v", err)
	}
	if total != 2 || len(list) != 2 {
		t.Fatalf("期望节点 11 的 2 条证书，实际 total=%d len=%d", total, len(list))
	}

	list, total, err = svc.ListSDWANCerts(context.Background(), &SDWANCertQuery{Kind: "mgmt", Status: "issued", Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("按类型/状态过滤失败: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].Serial != "s-3" {
		t.Fatalf("期望仅 mgmt/issued 的 s-3，实际 total=%d list=%+v", total, list)
	}

	list, total, err = svc.ListSDWANCerts(context.Background(), &SDWANCertQuery{Keyword: "alpha", Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("关键字查询失败: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].Serial != "s-1" {
		t.Fatalf("期望关键字 alpha 命中 s-1，实际 total=%d list=%+v", total, list)
	}

	list, total, err = svc.ListSDWANCerts(context.Background(), &SDWANCertQuery{Page: 2, PageSize: 2}, p1)
	if err != nil {
		t.Fatalf("分页查询失败: %v", err)
	}
	if total != 3 || len(list) != 1 {
		t.Fatalf("期望第 2 页 1 条，实际 total=%d len=%d", total, len(list))
	}

	list, total, err = svc.ListSDWANCerts(context.Background(), &SDWANCertQuery{Page: 1, PageSize: 10}, sdwanTestPrincipal(2))
	if err != nil {
		t.Fatalf("租户 2 查询失败: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].Serial != "s-4" {
		t.Fatalf("期望租户 2 仅见 s-4，实际 total=%d list=%+v", total, list)
	}
}

func TestSDWANListConfigDeliveriesFiltersAndTenantIsolation(t *testing.T) {
	svc, _ := newSDWANTestService(t)
	rows := []*entity.SDWANConfigDelivery{
		{TenantID: 1, NodeID: 11, NetworkID: 21, Kind: "network", Status: "acked", Version: 1},
		{TenantID: 1, NodeID: 12, NetworkID: 22, Kind: "policy", Status: "pending", Version: 2},
		{TenantID: 1, NodeID: 11, NetworkID: 21, Kind: "network", Status: "pending", Version: 3},
		{TenantID: 2, NodeID: 11, NetworkID: 21, Kind: "network", Status: "acked", Version: 4},
	}
	for _, row := range rows {
		mustSeedSDWANConfigDelivery(t, svc, row)
	}
	p1 := sdwanTestPrincipal(1)

	list, total, err := svc.ListSDWANConfigDeliveries(context.Background(), &SDWANConfigDeliveryQuery{Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("查询下发记录失败: %v", err)
	}
	if total != 3 || len(list) != 3 {
		t.Fatalf("期望本租户 3 条下发记录，实际 total=%d len=%d", total, len(list))
	}
	for _, row := range list {
		if row.TenantID != 1 {
			t.Fatalf("出现跨租户下发记录: tenant=%d id=%d", row.TenantID, row.ID)
		}
	}

	list, total, err = svc.ListSDWANConfigDeliveries(context.Background(), &SDWANConfigDeliveryQuery{NodeID: 11, NetworkID: 21, Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("按节点/网络过滤失败: %v", err)
	}
	if total != 2 || len(list) != 2 {
		t.Fatalf("期望节点 11/网络 21 的 2 条记录，实际 total=%d len=%d", total, len(list))
	}

	list, total, err = svc.ListSDWANConfigDeliveries(context.Background(), &SDWANConfigDeliveryQuery{Kind: "policy", Status: "pending", Page: 1, PageSize: 10}, p1)
	if err != nil {
		t.Fatalf("按类型/状态过滤失败: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].Version != 2 {
		t.Fatalf("期望仅 policy/pending 的版本 2，实际 total=%d list=%+v", total, list)
	}

	list, total, err = svc.ListSDWANConfigDeliveries(context.Background(), &SDWANConfigDeliveryQuery{Page: 2, PageSize: 2}, p1)
	if err != nil {
		t.Fatalf("分页查询失败: %v", err)
	}
	if total != 3 || len(list) != 1 {
		t.Fatalf("期望第 2 页 1 条，实际 total=%d len=%d", total, len(list))
	}

	list, total, err = svc.ListSDWANConfigDeliveries(context.Background(), &SDWANConfigDeliveryQuery{Page: 1, PageSize: 10}, sdwanTestPrincipal(2))
	if err != nil {
		t.Fatalf("租户 2 查询失败: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].Version != 4 {
		t.Fatalf("期望租户 2 仅见版本 4，实际 total=%d list=%+v", total, list)
	}
}
