package service

// 本文件覆盖 WS4-4b 区域（region）与控制器对等体（controller peer）：
// 区域 CRUD/层级约束/编码全局唯一（含软删除占用）/跨租户隔离/删除保护、
// 对等体 CRUD/角色与地址校验/同步令牌加密与脱敏、同步版本记录与回退拒绝。

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

func sdwanIntPtr(v int) *int { return &v }

func sdwanUint64Ptr(v uint64) *uint64 { return &v }

func TestSDWANRegionCRUDAndHierarchy(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	hq, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "总部", Code: "hq", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建总部区域失败: %v", err)
	}
	if hq.ParentID != 0 || hq.Level != 1 || hq.TenantID != 1 {
		t.Fatalf("总部区域字段异常: %+v", hq)
	}

	// 层级 2 必须挂上级；层级 3 必须挂层级 2。
	region, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		ParentID: hq.ID, Name: "华东", Code: "east", Level: 2, Status: 1,
		PublicURL: "https://east.example.com", Controller: "ctrl-east",
	}, p1)
	if err != nil {
		t.Fatalf("创建二级区域失败: %v", err)
	}
	if region.ParentID != hq.ID || region.Level != 2 {
		t.Fatalf("二级区域字段异常: %+v", region)
	}
	if _, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		ParentID: region.ID, Name: "边缘", Code: "edge-1", Level: 3, Status: 1,
	}, p1); err != nil {
		t.Fatalf("创建三级区域失败: %v", err)
	}

	// 层级 1 不能指定上级。
	requireSDWANCode(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			ParentID: hq.ID, Name: "伪总部", Code: "fake-hq", Level: 1, Status: 1,
		}, p1)
		return err
	}(), errs.ErrBadRequest.Code)

	// 层级 2 不指定上级。
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			Name: "无父区域", Code: "orphan", Level: 2, Status: 1,
		}, p1)
		return err
	}(), "必须指定上级区域")

	// 上级层级必须恰为当前层级减一（层级 1 不能作为层级 3 的上级）。
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			ParentID: hq.ID, Name: "跳级区域", Code: "skip-level", Level: 3, Status: 1,
		}, p1)
		return err
	}(), "上级区域层级必须为当前层级减一")

	// 非法编码。
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			Name: "非法编码", Code: "Bad_Code", Level: 1, Status: 1,
		}, p1)
		return err
	}(), "区域编码格式不正确")

	// 编码全局唯一：其他租户也不能复用。
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			Name: "租户2总部", Code: "hq", Level: 1, Status: 1,
		}, sdwanTestPrincipal(2))
		return err
	}(), "区域编码已被占用")

	// 查询与列表过滤。
	got, err := svc.GetSDWANRegion(ctx, region.ID, p1)
	if err != nil || got.Code != "east" {
		t.Fatalf("查询区域失败 got=%+v err=%v", got, err)
	}
	list, total, err := svc.ListSDWANRegions(ctx, &SDWANRegionQuery{Level: sdwanIntPtr(2)}, p1)
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != region.ID {
		t.Fatalf("按层级过滤异常 total=%d list=%+v err=%v", total, list, err)
	}
	list, total, err = svc.ListSDWANRegions(ctx, &SDWANRegionQuery{ParentID: sdwanUint64Ptr(hq.ID)}, p1)
	if err != nil || total != 1 || list[0].ID != region.ID {
		t.Fatalf("按父区域过滤异常 total=%d list=%+v err=%v", total, list, err)
	}
	list, total, err = svc.ListSDWANRegions(ctx, &SDWANRegionQuery{Keyword: "eas"}, p1)
	if err != nil || total != 1 || list[0].ID != region.ID {
		t.Fatalf("关键词过滤异常 total=%d list=%+v err=%v", total, list, err)
	}
	list, total, err = svc.ListSDWANRegions(ctx, &SDWANRegionQuery{Status: sdwanIntPtr(0)}, p1)
	if err != nil || total != 0 || len(list) != 0 {
		t.Fatalf("按状态过滤异常 total=%d list=%+v err=%v", total, list, err)
	}
	if _, _, err := svc.ListSDWANRegions(ctx, &SDWANRegionQuery{Level: sdwanIntPtr(9)}, p1); err == nil {
		t.Fatal("非法层级过滤应报错")
	} else {
		requireSDWANCode(t, err, errs.ErrBadRequest.Code)
	}

	// 修改区域（编码留空沿用原值）。
	updated, err := svc.UpdateSDWANRegion(ctx, region.ID, &SDWANRegionReq{
		ParentID: hq.ID, Name: "华东区域", Code: "", Level: 0, Status: 1,
		PublicURL: "https://east2.example.com",
	}, p1)
	if err != nil {
		t.Fatalf("更新区域失败: %v", err)
	}
	if updated.Name != "华东区域" || updated.Code != "east" || updated.Level != 2 ||
		updated.PublicURL != "https://east2.example.com" {
		t.Fatalf("更新后的区域字段异常: %+v", updated)
	}

	// 跨租户查询与更新都返回区域不存在。
	requireSDWANCode(t, func() error {
		_, err := svc.GetSDWANRegion(ctx, region.ID, sdwanTestPrincipal(2))
		return err
	}(), errs.ErrRegionNotFound.Code)
	requireSDWANCode(t, func() error {
		_, err := svc.UpdateSDWANRegion(ctx, region.ID, &SDWANRegionReq{
			ParentID: hq.ID, Name: "越权", Code: "east", Level: 2, Status: 1,
		}, sdwanTestPrincipal(2))
		return err
	}(), errs.ErrRegionNotFound.Code)

	// 租户 2 列表只能看到自己的区域。
	list2, total2, err := svc.ListSDWANRegions(ctx, &SDWANRegionQuery{}, sdwanTestPrincipal(2))
	if err != nil || total2 != 0 || len(list2) != 0 {
		t.Fatalf("租户2不应看到租户1区域 total=%d list=%+v err=%v", total2, list2, err)
	}
}

func TestSDWANRegionCodeUniqueAcrossDeleted(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	region, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "临时区域", Code: "temp-region", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建区域失败: %v", err)
	}
	if err := svc.DeleteSDWANRegion(ctx, region.ID, p1); err != nil {
		t.Fatalf("删除区域失败: %v", err)
	}

	// 软删除后编码仍被占用，避免新旧区域编码相同导致配置歧义。
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			Name: "复用编码", Code: "temp-region", Level: 1, Status: 1,
		}, p1)
		return err
	}(), "含已删除区域")
}

func TestSDWANRegionDeleteProtection(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	hq, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "总部", Code: "del-hq", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建总部失败: %v", err)
	}
	child, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		ParentID: hq.ID, Name: "区域", Code: "del-child", Level: 2, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建子区域失败: %v", err)
	}

	// 有子区域时拒绝删除。
	requireSDWANMessage(t, svc.DeleteSDWANRegion(ctx, hq.ID, p1), "请先删除该区域下的子区域")

	// 子区域挂上对等体时拒绝删除。
	peer, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
		RegionID: child.ID, URL: "https://ctrl.example.com", Role: "peer", Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建对等体失败: %v", err)
	}
	requireSDWANMessage(t, svc.DeleteSDWANRegion(ctx, child.ID, p1), "请先删除该区域下的控制器对等体")

	if err := svc.DeleteSDWANControllerPeer(ctx, peer.ID, p1); err != nil {
		t.Fatalf("删除对等体失败: %v", err)
	}

	// 有效领导租约存在时拒绝删除。
	lease, ok, err := svc.AcquireSDWANHALeadership(ctx, child.ID, "ctrl-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("抢占租约失败 ok=%v err=%v", ok, err)
	}
	requireSDWANMessage(t, svc.DeleteSDWANRegion(ctx, child.ID, p1), "仍持有有效的领导租约")

	// 释放后可删除，并且租约行被硬删除。
	if err := svc.ReleaseSDWANHALeadership(ctx, child.ID, lease.Token); err != nil {
		t.Fatalf("释放租约失败: %v", err)
	}
	if err := svc.DeleteSDWANRegion(ctx, child.ID, p1); err != nil {
		t.Fatalf("删除子区域失败: %v", err)
	}
	var leaseRows int64
	if err := db.Unscoped().Model(&entity.SDWANHALease{}).
		Where("region_id = ?", child.ID).Count(&leaseRows).Error; err != nil {
		t.Fatalf("统计租约失败: %v", err)
	}
	if leaseRows != 0 {
		t.Fatalf("区域删除后租约行应被硬删除，实际 %d", leaseRows)
	}

	if err := svc.DeleteSDWANRegion(ctx, hq.ID, p1); err != nil {
		t.Fatalf("删除总部失败: %v", err)
	}

	// 重复删除与跨租户删除都返回区域不存在。
	requireSDWANCode(t, svc.DeleteSDWANRegion(ctx, hq.ID, p1), errs.ErrRegionNotFound.Code)
	other, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "他租户区域", Code: "other-tenant-region", Level: 1, Status: 1,
	}, sdwanTestPrincipal(2))
	if err != nil {
		t.Fatalf("创建他租户区域失败: %v", err)
	}
	requireSDWANCode(t, svc.DeleteSDWANRegion(ctx, other.ID, p1), errs.ErrRegionNotFound.Code)
}

func TestSDWANControllerPeerCRUD(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	region, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "总部", Code: "peer-hq", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建区域失败: %v", err)
	}

	const plainToken = "super-secret-sync-token"
	peer, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
		RegionID: region.ID, URL: "https://ctrl-1.example.com:8443",
		Role: "parent", Status: 1, SyncToken: plainToken,
	}, p1)
	if err != nil {
		t.Fatalf("创建对等体失败: %v", err)
	}
	if peer.Name != "https://ctrl-1.example.com:8443" {
		t.Fatalf("名称缺省时应回退为地址，实际 %q", peer.Name)
	}
	if peer.SyncTokenEnc == "" || strings.Contains(peer.SyncTokenEnc, plainToken) {
		t.Fatal("同步令牌应加密落库，不能是明文")
	}
	var stored entity.SDWANControllerPeer
	if err := db.Where("id = ?", peer.ID).Take(&stored).Error; err != nil {
		t.Fatalf("读取对等体失败: %v", err)
	}
	if stored.SyncTokenEnc != peer.SyncTokenEnc || strings.Contains(stored.SyncTokenEnc, plainToken) {
		t.Fatal("库中令牌应为密文")
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("序列化对等体失败: %v", err)
	}
	if strings.Contains(string(raw), plainToken) || strings.Contains(string(raw), "syncTokenEnc") {
		t.Fatalf("对等体 JSON 不应包含令牌或其字段: %s", raw)
	}

	// 地址、角色、区域校验。
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
			RegionID: region.ID, URL: "ftp://bad.example.com",
		}, p1)
		return err
	}(), "必须以 http:// 或 https:// 开头")
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
			RegionID: region.ID, URL: "https://x.example.com", Role: "boss",
		}, p1)
		return err
	}(), "角色仅支持")
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
			RegionID: 999999, URL: "https://x.example.com",
		}, p1)
		return err
	}(), "区域不存在或不属于当前租户")

	// 列表过滤。
	list, total, err := svc.ListSDWANControllerPeers(ctx, &SDWANControllerPeerQuery{RegionID: region.ID}, p1)
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != peer.ID {
		t.Fatalf("按区域过滤异常 total=%d list=%+v err=%v", total, list, err)
	}
	list, total, err = svc.ListSDWANControllerPeers(ctx, &SDWANControllerPeerQuery{Role: "peer"}, p1)
	if err != nil || total != 0 || len(list) != 0 {
		t.Fatalf("按角色过滤异常 total=%d list=%+v err=%v", total, list, err)
	}
	list, total, err = svc.ListSDWANControllerPeers(ctx, &SDWANControllerPeerQuery{Keyword: "ctrl-1"}, p1)
	if err != nil || total != 1 || list[0].ID != peer.ID {
		t.Fatalf("关键词过滤异常 total=%d list=%+v err=%v", total, list, err)
	}
	if _, _, err := svc.ListSDWANControllerPeers(ctx, &SDWANControllerPeerQuery{Role: "bogus"}, p1); err == nil {
		t.Fatal("非法角色过滤应报错")
	}

	// 更新时令牌留空保留原密文。
	updated, err := svc.UpdateSDWANControllerPeer(ctx, peer.ID, &SDWANControllerPeerReq{
		RegionID: region.ID, Name: "主控一", URL: "https://ctrl-1b.example.com",
		Role: "child", Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("更新对等体失败: %v", err)
	}
	if updated.Name != "主控一" || updated.Role != "child" || updated.URL != "https://ctrl-1b.example.com" {
		t.Fatalf("更新后的对等体字段异常: %+v", updated)
	}
	if updated.SyncTokenEnc != peer.SyncTokenEnc {
		t.Fatal("令牌留空更新不应覆盖原密文")
	}

	// 更新时提供新令牌则替换密文。
	rotated, err := svc.UpdateSDWANControllerPeer(ctx, peer.ID, &SDWANControllerPeerReq{
		RegionID: region.ID, URL: "https://ctrl-1b.example.com", Role: "child", Status: 1,
		SyncToken: "rotated-token",
	}, p1)
	if err != nil {
		t.Fatalf("轮换令牌失败: %v", err)
	}
	if rotated.SyncTokenEnc == peer.SyncTokenEnc {
		t.Fatal("提供新令牌时应更新密文")
	}

	// 跨租户查询/更新/删除都返回对等体不存在。
	requireSDWANCode(t, func() error {
		_, err := svc.GetSDWANControllerPeer(ctx, peer.ID, sdwanTestPrincipal(2))
		return err
	}(), errs.ErrControllerPeerNotFound.Code)
	requireSDWANCode(t, func() error {
		return svc.DeleteSDWANControllerPeer(ctx, peer.ID, sdwanTestPrincipal(2))
	}(), errs.ErrControllerPeerNotFound.Code)

	if err := svc.DeleteSDWANControllerPeer(ctx, peer.ID, p1); err != nil {
		t.Fatalf("删除对等体失败: %v", err)
	}
	requireSDWANCode(t, func() error {
		_, err := svc.GetSDWANControllerPeer(ctx, peer.ID, p1)
		return err
	}(), errs.ErrControllerPeerNotFound.Code)
	if n := sdwanCount(t, db, &entity.SDWANControllerPeer{}, "id = ?", peer.ID); n != 0 {
		t.Fatalf("软删除后默认查询不应返回该对等体，实际 %d", n)
	}
}

func TestSDWANControllerPeerSync(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	region, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "总部", Code: "sync-hq", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建区域失败: %v", err)
	}
	peer, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
		RegionID: region.ID, URL: "https://sync.example.com", Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建对等体失败: %v", err)
	}

	first, err := svc.RecordSDWANControllerPeerSync(ctx, peer.ID, 10, p1)
	if err != nil {
		t.Fatalf("记录同步失败: %v", err)
	}
	if first.LastVersion != 10 || first.LastSyncAt == nil {
		t.Fatalf("同步记录异常: %+v", first)
	}

	if _, err := svc.RecordSDWANControllerPeerSync(ctx, peer.ID, 12, p1); err != nil {
		t.Fatalf("递增同步版本失败: %v", err)
	}
	// 同版本重复上报应允许（幂等重放）。
	if _, err := svc.RecordSDWANControllerPeerSync(ctx, peer.ID, 12, p1); err != nil {
		t.Fatalf("同版本重复上报应允许: %v", err)
	}
	requireSDWANMessage(t, func() error {
		_, err := svc.RecordSDWANControllerPeerSync(ctx, peer.ID, 11, p1)
		return err
	}(), "同步版本号不能回退")
	requireSDWANCode(t, func() error {
		_, err := svc.RecordSDWANControllerPeerSync(ctx, peer.ID, -1, p1)
		return err
	}(), errs.ErrBadRequest.Code)
	requireSDWANCode(t, func() error {
		_, err := svc.RecordSDWANControllerPeerSync(ctx, peer.ID, 20, sdwanTestPrincipal(2))
		return err
	}(), errs.ErrControllerPeerNotFound.Code)
}

func TestSDWANRegionValidation(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	requireSDWANCode(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, nil, p1)
		return err
	}(), errs.ErrBadRequest.Code)
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{Code: "ok-code", Level: 1, Status: 1}, p1)
		return err
	}(), "区域名称不能为空")
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			Name: "非法状态", Code: "bad-status", Level: 1, Status: 2,
		}, p1)
		return err
	}(), "状态")
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
			Name: "非法地址", Code: "bad-url", Level: 1, Status: 1,
			PublicURL: "ctrl.example.com",
		}, p1)
		return err
	}(), "必须以 http:// 或 https:// 开头")

	// 对等体：空地址与过长名称。
	region, err := svc.CreateSDWANRegion(ctx, &SDWANRegionReq{
		Name: "总部", Code: "val-hq", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建区域失败: %v", err)
	}
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
			RegionID: region.ID, URL: "",
		}, p1)
		return err
	}(), "控制器地址不能为空")
	requireSDWANMessage(t, func() error {
		_, err := svc.CreateSDWANControllerPeer(ctx, &SDWANControllerPeerReq{
			RegionID: region.ID, URL: "https://x.example.com", Name: strings.Repeat("a", 129),
		}, p1)
		return err
	}(), "名称长度不能超过 128")
}
