package service

import (
	"context"
	"testing"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// TestSDWANInventoryLifecycle 覆盖型号/仓库/入库/预留/出库/调拨/退回/入网对账（仓储）。
func TestSDWANInventoryLifecycle(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	model, err := svc.CreateSDWANDeviceModel(ctx, &SDWANDeviceModelReq{
		Code: "box-x86", Name: "分支终端 8G", Vendor: "TestVendor", MemoryGB: 8, StorageGB: 64,
	}, p)
	if err != nil {
		t.Fatalf("创建型号失败: %v", err)
	}
	wh, err := svc.CreateSDWANWarehouse(ctx, &SDWANWarehouseReq{Code: "sh-main", Name: "上海总仓", Location: "上海"}, p)
	if err != nil {
		t.Fatalf("创建仓库失败: %v", err)
	}
	device, err := svc.CreateSDWANInventoryDevice(ctx, &SDWANInventoryDeviceReq{
		DeviceID: "dev-0001-aaaa-bbbb", SN: "SN-INV-1", ModelID: model.ID, WarehouseID: wh.ID, BatchNo: "B1",
	}, p)
	if err != nil {
		t.Fatalf("设备入库失败: %v", err)
	}
	if device.Status != "in_stock" || device.ModelCode != "box-x86" {
		t.Fatalf("入库状态不正确: %+v", device)
	}
	// 重复设备标识
	if _, err := svc.CreateSDWANInventoryDevice(ctx, &SDWANInventoryDeviceReq{
		DeviceID: "dev-0001-aaaa-bbbb", SN: "SN-INV-2", ModelID: model.ID, WarehouseID: wh.ID,
	}, p); err == nil {
		t.Fatal("重复设备标识应被拒绝")
	}
	// 预留必须选择项目档案
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{Action: "reserve"}, p); err == nil {
		t.Fatal("预留未选项目应被拒绝")
	}
	// 项目不存在时应提示先创建
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{
		Action: "reserve", Project: "不存在的项目",
	}, p); err == nil {
		t.Fatal("未登记项目名应被拒绝")
	}
	proj, err := svc.CreateSDWANProject(ctx, &SDWANProjectReq{
		Code: "p1", Name: "P1", Customer: "C1", Owner: "张三",
	}, p)
	if err != nil {
		t.Fatalf("创建项目失败: %v", err)
	}
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{
		Action: "reserve", ProjectID: proj.ID,
	}, p); err != nil {
		t.Fatalf("预留失败: %v", err)
	}
	out, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{
		Action: "outbound", ProjectID: proj.ID, Customer: "C1",
	}, p)
	if err != nil {
		t.Fatalf("出库失败: %v", err)
	}
	if out.Status != "shipped" || out.Project != "P1" || out.ProjectID != proj.ID {
		t.Fatalf("出库后项目归属不正确: %+v", out)
	}
	// 出库后入网对账：应置为 deployed
	if err := svc.BindSDWANInventoryOnEnroll(ctx, db, 1, "dev-0001-aaaa-bbbb", "SN-INV-1", 99); err != nil {
		t.Fatalf("入网对账失败: %v", err)
	}
	var fresh entity.SDWANInventoryDevice
	if err := db.Where("id = ?", device.ID).Take(&fresh).Error; err != nil {
		t.Fatal(err)
	}
	if fresh.Status != "deployed" || fresh.NodeID != 99 {
		t.Fatalf("入网后状态不正确: status=%s node=%d", fresh.Status, fresh.NodeID)
	}
	// 身份不匹配
	if err := svc.BindSDWANInventoryOnEnroll(ctx, db, 1, "dev-0001-aaaa-bbbb", "OTHER-SN", 99); err == nil {
		t.Fatal("SN 不匹配应被拒绝")
	}
	// 退回 + 重新入库 + 调拨 + 报废
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{Action: "return"}, p); err != nil {
		t.Fatalf("退回失败: %v", err)
	}
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{Action: "restock"}, p); err != nil {
		t.Fatalf("重新入库失败: %v", err)
	}
	wh2, _ := svc.CreateSDWANWarehouse(ctx, &SDWANWarehouseReq{Code: "bj-main", Name: "北京仓"}, p)
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{Action: "transfer", WarehouseID: wh2.ID}, p); err != nil {
		t.Fatalf("调拨失败: %v", err)
	}
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, device.ID, &SDWANInventoryActionReq{Action: "scrap", Reason: "故障"}, p); err != nil {
		t.Fatalf("报废失败: %v", err)
	}
	// 流水至少包含 inbound/reserve/outbound/deploy/return/restock/transfer/scrap
	movements, total, err := svc.ListSDWANStockMovements(ctx, &SDWANInventoryQuery{Page: 1, PageSize: 50}, p)
	if err != nil {
		t.Fatalf("查询流水失败: %v", err)
	}
	if total < 8 {
		t.Fatalf("流水数量不足: %d (%d)", total, len(movements))
	}
	// 授权信息
	auth := svc.SDWANAgentAuthorizationInfo(ctx, 1, 99, "dev-0001-aaaa-bbbb")
	if !auth.Registered || auth.Status != "scrapped" || auth.Project != "P1" {
		t.Fatalf("授权信息不正确: %+v", auth)
	}
}

// TestSDWANInventoryRequiredEnrollment 库存强制模式下：未登记/未出库设备禁止入网。
func TestSDWANInventoryRequiredEnrollment(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	svc.Cfg.SDWAN.InventoryRequired = true

	if err := svc.BindSDWANInventoryOnEnroll(ctx, db, 1, "unknown-device-1", "SN-X", 1); err == nil {
		t.Fatal("未登记设备应被拒绝入网")
	}
	model, _ := svc.CreateSDWANDeviceModel(ctx, &SDWANDeviceModelReq{Code: "m1", Name: "M1"}, p)
	wh, _ := svc.CreateSDWANWarehouse(ctx, &SDWANWarehouseReq{Code: "w1", Name: "W1"}, p)
	dev, err := svc.CreateSDWANInventoryDevice(ctx, &SDWANInventoryDeviceReq{
		DeviceID: "stock-device-1", SN: "SN-STOCK", ModelID: model.ID, WarehouseID: wh.ID,
	}, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.BindSDWANInventoryOnEnroll(ctx, db, 1, "stock-device-1", "SN-STOCK", 1); err == nil {
		t.Fatal("未出库设备应被拒绝入网")
	}
	proj, err := svc.CreateSDWANProject(ctx, &SDWANProjectReq{Code: "p", Name: "P"}, p)
	if err != nil {
		t.Fatalf("创建项目失败: %v", err)
	}
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, dev.ID, &SDWANInventoryActionReq{Action: "outbound", ProjectID: proj.ID}, p); err != nil {
		t.Fatal(err)
	}
	if err := svc.BindSDWANInventoryOnEnroll(ctx, db, 1, "stock-device-1", "SN-STOCK", 1); err != nil {
		t.Fatalf("出库后应允许入网: %v", err)
	}
}
