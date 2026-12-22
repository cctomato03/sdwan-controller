package service

import (
	"context"
	"testing"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// 本文件覆盖指标 38/40 流量采集服务：
// 按网络维度创建/启停任务、类型校验、节点与网络绑定校验、租户隔离、
// 采集结果批量上报的全有或全无语义、分页检索与软删除。

func TestSDWANTrafficTaskLifecycle(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("流量网络", "traffic-net", "10.80.0.0/24"))
	node := mustCreateSDWANNode(t, svc, p, "SN-TRAFFIC-1")
	mustBindSDWANNode(t, db, p.TenantID, node.ID, net.ID, "10.80.0.11", "active")

	// 新建：默认停止，间隔缺省 60。
	task, err := svc.CreateSDWANTrafficTask(ctx, &SDWANTrafficTaskReq{
		Name: "全网连接跟踪", NetworkID: net.ID, Type: "conntrack",
	}, p)
	if err != nil {
		t.Fatalf("创建流量采集任务失败: %v", err)
	}
	if task.Status != "stopped" || task.Interval != 60 || task.NetworkID != net.ID {
		t.Fatalf("任务默认值不正确: %+v", task)
	}

	// 类型非法拒绝。
	if _, err := svc.CreateSDWANTrafficTask(ctx, &SDWANTrafficTaskReq{
		Name: "错误类型", NetworkID: net.ID, Type: "sflow",
	}, p); err == nil {
		t.Fatal("非法的采集类型应被拒绝")
	}
	// 缺少网络拒绝。
	if _, err := svc.CreateSDWANTrafficTask(ctx, &SDWANTrafficTaskReq{
		Name: "无网络", Type: "netflow",
	}, p); err == nil {
		t.Fatal("缺少虚拟网络应被拒绝")
	}
	// 他租户网络不可见。
	p2 := sdwanTestPrincipal(2)
	if _, err := svc.CreateSDWANTrafficTask(ctx, &SDWANTrafficTaskReq{
		Name: "越权网络", NetworkID: net.ID, Type: "netflow",
	}, p2); err == nil {
		t.Fatal("跨租户网络应被拒绝")
	}
	// 节点未加入该网络拒绝。
	otherNet := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("另一个网络", "traffic-net2", "10.81.0.0/24"))
	if _, err := svc.CreateSDWANTrafficTask(ctx, &SDWANTrafficTaskReq{
		Name: "未绑定节点", NetworkID: otherNet.ID, NodeID: node.ID, Type: "pcap",
	}, p); err == nil {
		t.Fatal("节点未加入该网络应被拒绝")
	}

	// 指定节点的任务可创建。
	scoped, err := svc.CreateSDWANTrafficTask(ctx, &SDWANTrafficTaskReq{
		Name: "节点流量", NetworkID: net.ID, NodeID: node.ID, Type: "NetFlow",
	}, p)
	if err != nil {
		t.Fatalf("创建节点级任务失败: %v", err)
	}
	if scoped.Type != "netflow" {
		t.Fatalf("采集类型应归一化为小写: %s", scoped.Type)
	}

	// 列表：按网络与类型筛选。
	list, err := svc.ListSDWANTrafficTasks(ctx, &SDWANTrafficTaskQuery{NetworkID: net.ID, Type: "netflow"}, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != scoped.ID {
		t.Fatalf("按网络/类型筛选结果不正确: %+v", list)
	}
	// 租户隔离：另一个租户看不到。
	if other, _ := svc.ListSDWANTrafficTasks(ctx, nil, p2); len(other) != 0 {
		t.Fatalf("其他租户不应看到任务: %+v", other)
	}

	// 编辑。
	updated, err := svc.UpdateSDWANTrafficTask(ctx, task.ID, &SDWANTrafficTaskReq{
		Name: "全网连接跟踪-改", NetworkID: net.ID, Type: "conntrack", Interval: 120,
		Filter: "port 443", Target: "syslog",
	}, p)
	if err != nil {
		t.Fatalf("编辑任务失败: %v", err)
	}
	if updated.Name != "全网连接跟踪-改" || updated.Interval != 120 || updated.Filter != "port 443" {
		t.Fatalf("编辑未生效: %+v", updated)
	}
	// 越权编辑。
	if _, err := svc.UpdateSDWANTrafficTask(ctx, task.ID, &SDWANTrafficTaskReq{
		Name: "越权", NetworkID: net.ID, Type: "conntrack",
	}, p2); err == nil {
		t.Fatal("跨租户编辑应被拒绝")
	}

	// 启停。
	if _, err := svc.SetSDWANTrafficTaskStatus(ctx, task.ID, "running", p); err != nil {
		t.Fatalf("开启任务失败: %v", err)
	}
	got, _ := svc.GetSDWANTrafficTask(ctx, task.ID, p)
	if got.Status != "running" {
		t.Fatalf("任务状态应为 running: %+v", got)
	}
	if _, err := svc.SetSDWANTrafficTaskStatus(ctx, task.ID, "stopped", p); err != nil {
		t.Fatalf("停止任务失败: %v", err)
	}
	// error 不允许通过状态接口手工设置。
	if _, err := svc.SetSDWANTrafficTaskStatus(ctx, task.ID, "error", p); err == nil {
		t.Fatal("手工设置 error 状态应被拒绝")
	}

	// 删除后不可见。
	if err := svc.DeleteSDWANTrafficTask(ctx, task.ID, p); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}
	_, err = svc.GetSDWANTrafficTask(ctx, task.ID, p)
	requireSDWANCode(t, err, errs.ErrTrafficTaskNotFound.Code)
	// 重复删除返回不存在。
	requireSDWANCode(t, svc.DeleteSDWANTrafficTask(ctx, task.ID, p), errs.ErrTrafficTaskNotFound.Code)
}

func TestSDWANTrafficIngestAndQuery(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("采集网络", "ingest-net", "10.82.0.0/24"))
	node := mustCreateSDWANNode(t, svc, p, "SN-INGEST-1")
	mustBindSDWANNode(t, db, p.TenantID, node.ID, net.ID, "10.82.0.11", "active")
	task, err := svc.CreateSDWANTrafficTask(ctx, &SDWANTrafficTaskReq{
		Name: "采集任务", NetworkID: net.ID, NodeID: node.ID, Type: "conntrack",
	}, p)
	if err != nil {
		t.Fatal(err)
	}

	// 成功上报两条。
	res, err := svc.IngestSDWANTrafficRecords(ctx, &SDWANTrafficIngestReq{
		Records: []SDWANTrafficRecordReq{
			{TaskID: task.ID, NetworkID: net.ID, NodeID: node.ID, Src: "10.82.0.11", Dst: "10.82.0.12",
				Protocol: "TCP", SrcPort: 40000, DstPort: 443, Bytes: 1024, Packets: 8, App: "https"},
			{TaskID: task.ID, NetworkID: net.ID, NodeID: node.ID, Src: "10.82.0.12", Dst: "10.82.0.11",
				Protocol: "udp", SrcPort: 53, DstPort: 53000, Bytes: 128, Packets: 2, App: "dns"},
		},
	}, p)
	if err != nil {
		t.Fatalf("上报流量记录失败: %v", err)
	}
	if res.Accepted != 2 {
		t.Fatalf("接受条数应为 2: %+v", res)
	}
	// 上报后任务最近运行时间被刷新。
	reloaded, _ := svc.GetSDWANTrafficTask(ctx, task.ID, p)
	if reloaded.LastRunAt == nil {
		t.Fatal("上报后应刷新任务 last_run_at")
	}

	// 分页查询与筛选。
	rows, total, err := svc.ListSDWANTrafficRecords(ctx, &SDWANTrafficRecordQuery{NetworkID: net.ID, Page: 1, PageSize: 10}, p)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(rows) != 2 {
		t.Fatalf("记录总数应 2: total=%d len=%d", total, len(rows))
	}
	protoRows, total, err := svc.ListSDWANTrafficRecords(ctx, &SDWANTrafficRecordQuery{Protocol: "tcp"}, p)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(protoRows) != 1 || protoRows[0].Protocol != "tcp" {
		t.Fatalf("按协议筛选不正确: %+v", protoRows)
	}
	// 租户隔离。
	if _, otherTotal, _ := svc.ListSDWANTrafficRecords(ctx, nil, sdwanTestPrincipal(2)); otherTotal != 0 {
		t.Fatalf("其他租户不应看到记录: %d", otherTotal)
	}

	// 任务网络与记录网络不一致：整体拒绝。
	if _, err := svc.IngestSDWANTrafficRecords(ctx, &SDWANTrafficIngestReq{
		Records: []SDWANTrafficRecordReq{
			{TaskID: task.ID, NetworkID: net.ID, Src: "10.82.0.11", Dst: "10.82.0.12"},
			{TaskID: task.ID, NetworkID: 999999, Src: "10.82.0.11", Dst: "10.82.0.12"},
		},
	}, p); err == nil {
		t.Fatal("任务网络与记录网络不一致应整体拒绝")
	}
	// 跨租户网络：拒绝。
	if _, err := svc.IngestSDWANTrafficRecords(ctx, &SDWANTrafficIngestReq{
		Records: []SDWANTrafficRecordReq{{NetworkID: net.ID, Src: "10.82.0.11"}},
	}, sdwanTestPrincipal(2)); err == nil {
		t.Fatal("跨租户上报应被拒绝")
	}
	// 空记录：拒绝。
	if _, err := svc.IngestSDWANTrafficRecords(ctx, &SDWANTrafficIngestReq{}, p); err == nil {
		t.Fatal("空记录应被拒绝")
	}

	// 拒绝后不应写入半成品：总数仍为 2。
	_, totalAfter, _ := svc.ListSDWANTrafficRecords(ctx, &SDWANTrafficRecordQuery{NetworkID: net.ID}, p)
	if totalAfter != 2 {
		t.Fatalf("失败上报后记录数应保持 2，实际 %d", totalAfter)
	}
}

func TestSDWANTrafficPrivacyMask(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("脱敏网络", "mask-net", "10.83.0.0/24"))

	rows := []*entity.SDWANTrafficRecord{{
		BaseLite:  entity.BaseLite{ID: 1},
		TenantID:  p.TenantID,
		NetworkID: net.ID,
		Src:       "10.83.0.11",
		Dst:       "10.83.0.12",
		Protocol:  "tcp",
	}}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}

	// 默认未开启脱敏时保留原值。
	plain, _, err := svc.ListSDWANTrafficRecords(ctx, nil, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) != 1 || plain[0].Src != "10.83.0.11" {
		t.Fatalf("未开启脱敏时不应改写地址: %+v", plain)
	}

	// 开启脱敏后地址被掩码。
	svc.Cfg.SDWAN.PrivacyMask = true
	masked, _, err := svc.ListSDWANTrafficRecords(ctx, nil, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(masked) != 1 || masked[0].Src == "10.83.0.11" || masked[0].Src == "" {
		t.Fatalf("开启脱敏后地址应被掩码: %+v", masked)
	}
}

var _ = errs.ErrTrafficTaskNotFound
