package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// newSDWANSyncTestService 构造带策略引擎 + 区域/绑定表的独立测试服务（指标 7/36）。
func newSDWANSyncTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	svc, db := newSDWANPolicyCRUDTestService(t)
	if err := db.AutoMigrate(&entity.SDWANRegion{}, &entity.SDWANControllerPeer{}, &entity.SDWANNodeNetwork{}); err != nil {
		t.Fatalf("迁移同步表失败: %v", err)
	}
	return svc, db
}

// TestSDWANSyncSnapshotApplyRoundTrip 验证快照构建→应用幂等：
// 第二次应用不再新增记录（按业务键 upsert），版本保持一致。
func TestSDWANSyncSnapshotApplyRoundTrip(t *testing.T) {
	ctx := context.Background()
	src, _ := newSDWANSyncTestService(t)
	p := sdwanTestPrincipal(1)

	// 源端准备：区域 + 一张网络 + 一条策略
	if _, err := src.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "同步区域", Code: "sync-region", Level: 1, Status: 1,
	}, p); err != nil {
		t.Fatalf("建区域失败: %v", err)
	}
	net, err := src.CreateSDWANNetwork(ctx, simpleSDWANNetworkReq("同步网", "sync-net", "10.90.0.0/24"), p)
	if err != nil {
		t.Fatalf("建网络失败: %v", err)
	}
	polReq := aclPolicyReq("sync-policy")
	polReq.NetworkIDs = strconv.FormatUint(net.ID, 10)
	if _, err := src.CreateSDWANPolicy(ctx, polReq, p); err != nil {
		t.Fatalf("建策略失败: %v", err)
	}

	snap, err := src.BuildSDWANSyncSnapshot(ctx, 1)
	if err != nil {
		t.Fatalf("构建快照失败: %v", err)
	}
	if snap.Revision <= 0 {
		t.Fatalf("快照版本应 > 0，实际 %d", snap.Revision)
	}
	if len(snap.Networks) == 0 || len(snap.Policies) == 0 {
		t.Fatalf("快照应包含网络与策略: net=%d pol=%d", len(snap.Networks), len(snap.Policies))
	}

	// 目标端：独立服务实例（独立 DB），应用快照两次，第二次不再新增。
	dst, _ := newSDWANSyncTestService(t)
	res1, err := dst.ApplySDWANSyncSnapshot(ctx, 1, snap)
	if err != nil {
		t.Fatalf("首次应用失败: %v", err)
	}
	if res1.Networks < 1 || res1.Policies < 1 {
		t.Fatalf("首次应用应新增记录: %+v", res1)
	}
	res2, err := dst.ApplySDWANSyncSnapshot(ctx, 1, snap)
	if err != nil {
		t.Fatalf("二次应用失败: %v", err)
	}
	if res2.Applied != 0 {
		t.Fatalf("二次应用应幂等（applied=0），实际 %+v", res2)
	}
}

// TestSDWANSyncPeersOncePushesWhenNewer 验证版本落后时推送到对等体，
// 成功后回写 last_version；版本已同步则跳过。
func TestSDWANSyncPeersOncePushesWhenNewer(t *testing.T) {
	ctx := context.Background()
	svc, _ := newSDWANSyncTestService(t)
	p := sdwanTestPrincipal(1)

	region, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "推送区域", Code: "push-region", Level: 1, Status: 1,
	}, p)
	if err != nil {
		t.Fatalf("建区域失败: %v", err)
	}
	if _, err := svc.CreateSDWANNetwork(ctx, simpleSDWANNetworkReq("推送网", "push-net", "10.91.0.0/24"), p); err != nil {
		t.Fatalf("建网络失败: %v", err)
	}

	var gotToken string
	var gotSnap SDWANSyncSnapshot
	peerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get(sdwanSyncTokenHeader)
		_ = json.NewDecoder(r.Body).Decode(&gotSnap)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"applied": 1}})
	}))
	defer peerSrv.Close()

	if _, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
		RegionID:  region.ID,
		Name:      "peer-a",
		URL:       peerSrv.URL,
		Role:      "peer",
		Status:    1,
		SyncToken: "shared-secret",
	}, p); err != nil {
		t.Fatalf("建对等体失败: %v", err)
	}

	pushed, err := svc.SyncSDWANControllerPeersOnce(ctx, 1)
	if err != nil {
		t.Fatalf("同步一轮失败: %v", err)
	}
	if pushed != 1 {
		t.Fatalf("应推送 1 次，实际 %d", pushed)
	}
	if gotToken != "shared-secret" {
		t.Errorf("同步令牌头 = %q", gotToken)
	}
	if len(gotSnap.Networks) == 0 {
		t.Error("推送载荷不含网络")
	}

	// 二次同步：last_version 已推进到等于 revision，应跳过。
	pushed, err = svc.SyncSDWANControllerPeersOnce(ctx, 1)
	if err != nil {
		t.Fatalf("二次同步失败: %v", err)
	}
	if pushed != 0 {
		t.Fatalf("版本已同步时应跳过，实际推送 %d 次", pushed)
	}
}

// TestVerifySDWANSyncToken 覆盖同步令牌常量时间比对。
func TestVerifySDWANSyncToken(t *testing.T) {
	if !VerifySDWANSyncToken("tok", "tok") {
		t.Error("相同令牌应返回 true")
	}
	if VerifySDWANSyncToken("", "tok") || VerifySDWANSyncToken("tok", "") {
		t.Error("任一为空应返回 false")
	}
	if VerifySDWANSyncToken("a", "b") {
		t.Error("不同令牌应返回 false")
	}
}
