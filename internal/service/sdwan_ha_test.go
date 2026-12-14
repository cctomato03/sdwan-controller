package service

// 本文件覆盖 WS4-4a 控制器领导租约：
// 抢占/续约/释放生命周期、过期接管、并发抢占唯一性、
// 租户隔离与视图脱敏、管理端强制释放、参数校验。

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

func mustCreateSDWANRegion(t *testing.T, db *gorm.DB, tenantID uint64, code string) *entity.SDWANRegion {
	t.Helper()
	region := &entity.SDWANRegion{
		Base:     entity.Base{ID: id.Next()},
		Name:     "区域-" + code,
		Code:     code,
		Level:    2,
		Status:   1,
		TenantID: tenantID,
	}
	if err := db.Create(region).Error; err != nil {
		t.Fatalf("创建区域 %s 失败: %v", code, err)
	}
	return region
}

// mustExpireSDWANHALease 把租约强行置为已过期，模拟主控崩溃后无人续约。
func mustExpireSDWANHALease(t *testing.T, db *gorm.DB, regionID uint64) {
	t.Helper()
	if err := db.Model(&entity.SDWANHALease{}).
		Where("region_id = ?", regionID).
		Update("expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatalf("强制租约过期失败: %v", err)
	}
}

func TestSDWANHALeaseAcquireExtendRelease(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	region := mustCreateSDWANRegion(t, db, 1, "ha-lifecycle")

	lease, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-a", 30*time.Second)
	if err != nil || !ok {
		t.Fatalf("抢占租约失败 ok=%v err=%v", ok, err)
	}
	if lease.Token == "" || lease.Holder != "ctrl-a" {
		t.Fatalf("租约内容异常: %+v", lease)
	}

	// 他人抢占：仍被占用，返回 busy 而非错误。
	current, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-b", 30*time.Second)
	if err != nil {
		t.Fatalf("他人抢占应返回 busy，实际错误: %v", err)
	}
	if ok {
		t.Fatal("租约未过期时不应被他人抢占")
	}
	if current == nil || current.Holder != "ctrl-a" {
		t.Fatalf("busy 时应返回当前持有者快照，实际: %+v", current)
	}

	// 错误 token 续约：拒绝。
	if _, ok, err := svc.ExtendSDWANHALeadership(ctx, region.ID, "ctrl-a", "bogus-token", 30*time.Second); err != nil || ok {
		t.Fatalf("错误 token 续约应失败 ok=%v err=%v", ok, err)
	}
	// 错误 holder 续约：拒绝。
	if _, ok, err := svc.ExtendSDWANHALeadership(ctx, region.ID, "ctrl-b", lease.Token, 30*time.Second); err != nil || ok {
		t.Fatalf("错误 holder 续约应失败 ok=%v err=%v", ok, err)
	}

	// 正确续约。
	extended, ok, err := svc.ExtendSDWANHALeadership(ctx, region.ID, "ctrl-a", lease.Token, 30*time.Second)
	if err != nil || !ok {
		t.Fatalf("续约失败 ok=%v err=%v", ok, err)
	}
	if !extended.ExpiresAt.After(lease.ExpiresAt) {
		t.Fatalf("续约后过期时间未延长: before=%v after=%v", lease.ExpiresAt, extended.ExpiresAt)
	}

	if leader, err := svc.IsSDWANHALeader(ctx, region.ID, lease.Token); err != nil || !leader {
		t.Fatalf("IsSDWANHALeader 应为 true，实际 leader=%v err=%v", leader, err)
	}
	if leader, err := svc.IsSDWANHALeader(ctx, region.ID, "bogus-token"); err != nil || leader {
		t.Fatalf("错误 token 不应被认为是 leader，实际 leader=%v err=%v", leader, err)
	}

	// 释放后立即可被他人接管，旧 token 失效。
	if err := svc.ReleaseSDWANHALeadership(ctx, region.ID, lease.Token); err != nil {
		t.Fatalf("释放租约失败: %v", err)
	}
	if leader, err := svc.IsSDWANHALeader(ctx, region.ID, lease.Token); err != nil || leader {
		t.Fatalf("释放后旧 token 不应有效，实际 leader=%v err=%v", leader, err)
	}
	taken, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-b", 30*time.Second)
	if err != nil || !ok {
		t.Fatalf("释放后他人应能立即接管 ok=%v err=%v", ok, err)
	}
	if taken.Holder != "ctrl-b" {
		t.Fatalf("接管者应为 ctrl-b，实际 %s", taken.Holder)
	}

	// 释放幂等：再到一次不报错。
	if err := svc.ReleaseSDWANHALeadership(ctx, region.ID, lease.Token); err != nil {
		t.Fatalf("重复释放应幂等，实际错误: %v", err)
	}
	if n := sdwanCount(t, db, &entity.SDWANHALease{}, "region_id = ?", region.ID); n != 1 {
		t.Fatalf("每区域应只有一条租约，实际 %d", n)
	}
}

func TestSDWANHALeaseExpiredTakeover(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	region := mustCreateSDWANRegion(t, db, 1, "ha-takeover")

	first, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-a", 30*time.Second)
	if err != nil || !ok {
		t.Fatalf("首次抢占失败 ok=%v err=%v", ok, err)
	}

	mustExpireSDWANHALease(t, db, region.ID)

	// 过期后旧主续约失败，必须重新抢占（这里不抢，直接验证失败）。
	if _, ok, err := svc.ExtendSDWANHALeadership(ctx, region.ID, "ctrl-a", first.Token, 30*time.Second); err != nil || ok {
		t.Fatalf("过期租约续约应失败 ok=%v err=%v", ok, err)
	}
	if leader, err := svc.IsSDWANHALeader(ctx, region.ID, first.Token); err != nil || leader {
		t.Fatalf("过期租约不应再是 leader，实际 leader=%v err=%v", leader, err)
	}

	// 他人可直接抢占过期租约。
	second, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-b", 30*time.Second)
	if err != nil || !ok {
		t.Fatalf("过期租约应可被接管 ok=%v err=%v", ok, err)
	}
	if second.Token == first.Token {
		t.Fatal("接管后 token 必须更换，避免旧主凭旧 token 复活")
	}
	if n := sdwanCount(t, db, &entity.SDWANHALease{}, "region_id = ?", region.ID); n != 1 {
		t.Fatalf("接管不应新增租约行，实际 %d", n)
	}
}

func TestSDWANHALeaseConcurrentAcquire(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	region := mustCreateSDWANRegion(t, db, 1, "ha-concurrent")

	const workers = 8
	type outcome struct {
		holder string
		ok     bool
		err    error
	}
	results := make([]outcome, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			holder := fmt.Sprintf("ctrl-%d", i)
			_, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, holder, 60*time.Second)
			results[i] = outcome{holder: holder, ok: ok, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	// 断言全部在主 goroutine 完成，避免在子 goroutine 调 t.Fatalf。
	winners := 0
	var winnerHolder string
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("并发抢占出现错误(holder=%s): %v", r.holder, r.err)
		}
		if r.ok {
			winners++
			winnerHolder = r.holder
		}
	}
	if winners != 1 {
		t.Fatalf("并发抢占必须恰好一个赢家，实际 %d", winners)
	}
	if n := sdwanCount(t, db, &entity.SDWANHALease{}, "region_id = ?", region.ID); n != 1 {
		t.Fatalf("并发抢占后应只有一条租约，实际 %d", n)
	}
	var stored entity.SDWANHALease
	if err := db.Where("region_id = ?", region.ID).Take(&stored).Error; err != nil {
		t.Fatalf("读取租约失败: %v", err)
	}
	if stored.Holder != winnerHolder {
		t.Fatalf("库中持有者 %s 与赢家 %s 不一致", stored.Holder, winnerHolder)
	}
}

func TestSDWANHALeaseListTenantIsolation(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()

	r1 := mustCreateSDWANRegion(t, db, 1, "ha-t1-a")
	r2 := mustCreateSDWANRegion(t, db, 1, "ha-t1-b")
	r3 := mustCreateSDWANRegion(t, db, 2, "ha-t2-a")

	if _, ok, err := svc.AcquireSDWANHALeadership(ctx, r1.ID, "ctrl-a", time.Minute); err != nil || !ok {
		t.Fatalf("租户1抢占失败 ok=%v err=%v", ok, err)
	}

	p1 := sdwanTestPrincipal(1)
	list, total, err := svc.ListSDWANHALeases(ctx, &SDWANHALeaseQuery{}, p1)
	if err != nil {
		t.Fatalf("列出租户1租约失败: %v", err)
	}
	if total != 2 || len(list) != 2 {
		t.Fatalf("租户1应看到 2 个区域，实际 total=%d len=%d", total, len(list))
	}
	byRegion := map[uint64]SDWANHALeaseView{}
	for _, v := range list {
		byRegion[v.RegionID] = v
	}
	if v := byRegion[r1.ID]; v.Status != sdwanHALeaseStatusActive || !v.Leader || v.Holder != "ctrl-a" {
		t.Fatalf("r1 租约视图异常: %+v", v)
	}
	if v := byRegion[r2.ID]; v.Status != sdwanHALeaseStatusNone || v.Leader {
		t.Fatalf("r2 无租约应展示 none: %+v", v)
	}

	// status 过滤。
	active, total, err := svc.ListSDWANHALeases(ctx, &SDWANHALeaseQuery{Status: "active"}, p1)
	if err != nil {
		t.Fatalf("按状态过滤失败: %v", err)
	}
	if total != 1 || len(active) != 1 || active[0].RegionID != r1.ID {
		t.Fatalf("active 过滤结果异常 total=%d list=%+v", total, active)
	}
	none, total, err := svc.ListSDWANHALeases(ctx, &SDWANHALeaseQuery{Status: "none"}, p1)
	if err != nil {
		t.Fatalf("按 none 过滤失败: %v", err)
	}
	if total != 1 || len(none) != 1 || none[0].RegionID != r2.ID {
		t.Fatalf("none 过滤结果异常 total=%d list=%+v", total, none)
	}

	// 分页：每页 1 条，total 保持过滤后总数。
	page1, total, err := svc.ListSDWANHALeases(ctx, &SDWANHALeaseQuery{Page: 1, PageSize: 1}, p1)
	if err != nil {
		t.Fatalf("分页查询失败: %v", err)
	}
	if total != 2 || len(page1) != 1 {
		t.Fatalf("分页结果异常 total=%d len=%d", total, len(page1))
	}
	page2, _, err := svc.ListSDWANHALeases(ctx, &SDWANHALeaseQuery{Page: 2, PageSize: 1}, p1)
	if err != nil || len(page2) != 1 {
		t.Fatalf("第二页结果异常 err=%v len=%d", err, len(page2))
	}
	if page1[0].RegionID == page2[0].RegionID {
		t.Fatal("分页两页不应返回同一区域")
	}

	// 越权单查：租户1 查租户2 的区域应返回区域不存在。
	if _, err := svc.GetSDWANHALease(ctx, r3.ID, p1); err == nil {
		t.Fatal("跨租户查询应失败")
	} else {
		requireSDWANCode(t, err, errs.ErrRegionNotFound.Code)
	}

	// 租户2 只能看到自己的区域，且状态为 none。
	list2, total2, err := svc.ListSDWANHALeases(ctx, &SDWANHALeaseQuery{}, sdwanTestPrincipal(2))
	if err != nil {
		t.Fatalf("列出租户2租约失败: %v", err)
	}
	if total2 != 1 || len(list2) != 1 || list2[0].RegionID != r3.ID || list2[0].Status != sdwanHALeaseStatusNone {
		t.Fatalf("租户2列表异常 total=%d list=%+v", total2, list2)
	}
}

func TestSDWANHALeaseViewHidesToken(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	region := mustCreateSDWANRegion(t, db, 1, "ha-view")

	lease, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("抢占失败 ok=%v err=%v", ok, err)
	}

	view, err := svc.GetSDWANHALease(ctx, region.ID, sdwanTestPrincipal(1))
	if err != nil {
		t.Fatalf("查询租约视图失败: %v", err)
	}
	if view.RegionID != region.ID || view.RegionCode != region.Code || view.RegionName != region.Name {
		t.Fatalf("视图区域信息不匹配: %+v", view)
	}
	if view.Status != sdwanHALeaseStatusActive || !view.Leader {
		t.Fatalf("活跃租约视图异常: %+v", view)
	}
	if view.ExpiresAt == nil || view.RenewedAt == nil {
		t.Fatalf("视图应包含过期与续约时间: %+v", view)
	}
	if view.ExpiresAt.Before(lease.ExpiresAt.Add(-time.Second)) {
		t.Fatalf("视图过期时间异常: view=%v lease=%v", view.ExpiresAt, lease.ExpiresAt)
	}

	// 过期视图派生为 expired 且 leader=false。
	mustExpireSDWANHALease(t, db, region.ID)
	view, err = svc.GetSDWANHALease(ctx, region.ID, sdwanTestPrincipal(1))
	if err != nil {
		t.Fatalf("过期后查询视图失败: %v", err)
	}
	if view.Status != sdwanHALeaseStatusExpired || view.Leader {
		t.Fatalf("过期租约视图应派生为 expired: %+v", view)
	}
}

func TestSDWANHALeaseReleaseByAdmin(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	region := mustCreateSDWANRegion(t, db, 1, "ha-admin-release")

	if _, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-a", time.Minute); err != nil || !ok {
		t.Fatalf("抢占失败 ok=%v err=%v", ok, err)
	}

	view, err := svc.ReleaseSDWANHALease(ctx, region.ID, sdwanTestPrincipal(1))
	if err != nil {
		t.Fatalf("管理端释放失败: %v", err)
	}
	if view.Status != sdwanHALeaseStatusReleased || view.Leader {
		t.Fatalf("管理端释放后视图异常: %+v", view)
	}

	// 释放后他人可立即接管。
	if _, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-b", time.Minute); err != nil || !ok {
		t.Fatalf("管理端释放后应可立即接管 ok=%v err=%v", ok, err)
	}

	// 越权释放：区域不存在。
	other := mustCreateSDWANRegion(t, db, 2, "ha-admin-other")
	if _, err := svc.ReleaseSDWANHALease(ctx, other.ID, sdwanTestPrincipal(1)); err == nil {
		t.Fatal("跨租户管理端释放应失败")
	} else {
		requireSDWANCode(t, err, errs.ErrRegionNotFound.Code)
	}
}

func TestSDWANHALeaseValidation(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	region := mustCreateSDWANRegion(t, db, 1, "ha-validate")

	cases := []struct {
		name     string
		call     func() error
		wantCode int
	}{
		{
			name: "缺区域 ID",
			call: func() error {
				_, _, err := svc.AcquireSDWANHALeadership(ctx, 0, "ctrl-a", time.Minute)
				return err
			},
			wantCode: errs.ErrBadRequest.Code,
		},
		{
			name: "空持有者",
			call: func() error {
				_, _, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "   ", time.Minute)
				return err
			},
			wantCode: errs.ErrBadRequest.Code,
		},
		{
			name: "TTL 过短",
			call: func() error {
				_, _, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-a", time.Second)
				return err
			},
			wantCode: errs.ErrBadRequest.Code,
		},
		{
			name: "TTL 过长",
			call: func() error {
				_, _, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-a", 11*time.Minute)
				return err
			},
			wantCode: errs.ErrBadRequest.Code,
		},
		{
			name: "非法状态过滤",
			call: func() error {
				_, _, err := svc.ListSDWANHALeases(ctx, &SDWANHALeaseQuery{Status: "bogus"}, sdwanTestPrincipal(1))
				return err
			},
			wantCode: errs.ErrBadRequest.Code,
		},
		{
			name: "续约缺 token",
			call: func() error {
				_, _, err := svc.ExtendSDWANHALeadership(ctx, region.ID, "ctrl-a", "", time.Minute)
				return err
			},
			wantCode: errs.ErrBadRequest.Code,
		},
		{
			name: "释放缺 token",
			call: func() error {
				return svc.ReleaseSDWANHALeadership(ctx, region.ID, "")
			},
			wantCode: errs.ErrBadRequest.Code,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireSDWANCode(t, tc.call(), tc.wantCode)
		})
	}

	// TTL=0 走默认值，应成功。
	lease, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, "ctrl-a", 0)
	if err != nil || !ok {
		t.Fatalf("默认 TTL 抢占失败 ok=%v err=%v", ok, err)
	}
	now := time.Now().UTC()
	if lease.ExpiresAt.Before(now.Add(sdwanHALeaseDefaultTTL-time.Minute)) ||
		lease.ExpiresAt.After(now.Add(sdwanHALeaseDefaultTTL+time.Minute)) {
		t.Fatalf("默认 TTL 未生效: expiresAt=%v", lease.ExpiresAt)
	}
}
