package service

import (
	"context"
	"testing"
	"time"
)

func mustTime(t *testing.T, v string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, v)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

// TestSDWANProjectLifecycle 项目档案：新增/编辑改名同步库存/统计/删除保护。
func TestSDWANProjectLifecycle(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	// 新增
	proj, err := svc.CreateSDWANProject(ctx, &SDWANProjectReq{
		Code: "sh-demo", Name: "上海示范项目", Customer: "示例客户", Owner: "李四",
	}, p)
	if err != nil {
		t.Fatalf("创建项目失败: %v", err)
	}
	if proj.Status != 1 || proj.Code != "sh-demo" {
		t.Fatalf("项目默认状态不正确: %+v", proj)
	}
	// 编码重复
	if _, err := svc.CreateSDWANProject(ctx, &SDWANProjectReq{Code: "sh-demo", Name: "重复"}, p); err == nil {
		t.Fatal("项目编码重复应被拒绝")
	}
	// 结束早于开始
	start := mustTime(t, "2026-01-10T00:00:00+08:00")
	end := mustTime(t, "2026-01-01T00:00:00+08:00")
	if _, err := svc.CreateSDWANProject(ctx, &SDWANProjectReq{
		Code: "bad-time", Name: "时间错误", StartedAt: &start, EndedAt: &end,
	}, p); err == nil {
		t.Fatal("结束时间早于开始时间应被拒绝")
	}

	// 建型号/仓库/设备并出库到该项目
	model, _ := svc.CreateSDWANDeviceModel(ctx, &SDWANDeviceModelReq{Code: "m-p", Name: "M-P"}, p)
	wh, _ := svc.CreateSDWANWarehouse(ctx, &SDWANWarehouseReq{Code: "w-p", Name: "W-P"}, p)
	dev, err := svc.CreateSDWANInventoryDevice(ctx, &SDWANInventoryDeviceReq{
		DeviceID: "proj-dev-1", SN: "SN-P1", ModelID: model.ID, WarehouseID: wh.ID,
	}, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, dev.ID, &SDWANInventoryActionReq{
		Action: "outbound", ProjectID: proj.ID,
	}, p); err != nil {
		t.Fatalf("出库到项目失败: %v", err)
	}

	// 列表带统计
	list, err := svc.ListSDWANProjects(ctx, p, "sh-demo", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Stat.Total != 1 || list[0].Stat.Shipped != 1 {
		t.Fatalf("项目统计不正确: %+v", list)
	}
	// 只取启用的项目
	enabled, _ := svc.ListSDWANProjects(ctx, p, "", nil, true)
	if len(enabled) != 1 {
		t.Fatalf("启用项目应有 1 个: %d", len(enabled))
	}

	// 有设备时禁止删除
	if err := svc.DeleteSDWANProject(ctx, proj.ID, p); err == nil {
		t.Fatal("项目下仍有设备时删除应被拒绝")
	}

	// 改名：库存设备的项目名称同步
	if err := svc.UpdateSDWANProject(ctx, proj.ID, &SDWANProjectReq{
		Code: "sh-demo", Name: "上海示范项目（二期）", Customer: "示例客户",
	}, p); err != nil {
		t.Fatalf("编辑项目失败: %v", err)
	}
	got, total, err := svc.ListSDWANInventoryDevices(ctx, &SDWANInventoryQuery{ProjectID: proj.ID}, p)
	if err != nil || total != 1 || len(got) != 1 {
		t.Fatalf("按项目筛选设备失败: %d %v", total, err)
	}
	if got[0].Project != "上海示范项目（二期）" || got[0].ProjectID != proj.ID {
		t.Fatalf("项目改名未同步到设备: %+v", got[0])
	}

	// 停用后不允许再出库到该项目
	disabled := 0
	if err := svc.UpdateSDWANProject(ctx, proj.ID, &SDWANProjectReq{
		Code: "sh-demo", Name: "上海示范项目（二期）", Status: &disabled,
	}, p); err != nil {
		t.Fatal(err)
	}
	dev2, _ := svc.CreateSDWANInventoryDevice(ctx, &SDWANInventoryDeviceReq{
		DeviceID: "proj-dev-2", SN: "SN-P2", ModelID: model.ID, WarehouseID: wh.ID,
	}, p)
	if _, err := svc.ChangeSDWANInventoryStatus(ctx, dev2.ID, &SDWANInventoryActionReq{
		Action: "outbound", ProjectID: proj.ID,
	}, p); err == nil {
		t.Fatal("停用项目不允许出库")
	}
}
