package ipam

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// TestManager 覆盖 IPAM 层的关键路径：地址保留判定、主机数计算、
// 首个可用地址、动态/静态分配、预留、释放与复用、用量统计、地址耗尽与租户隔离。

const (
	testTenantID  uint64 = 1
	testNetworkID uint64 = 10
)

func newTestManager(t *testing.T) (*Manager, *gorm.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ipam.db")
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&entity.SDWANSubnet{}, &entity.SDWANIPAllocation{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return New(db), db
}

func requireCode(t *testing.T, err error, want int) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误码 %d，实际 nil", want)
	}
	var ae *errs.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("期望 AppError(%d)，实际 %T: %v", want, err, err)
	}
	if ae.Code != want {
		t.Fatalf("期望错误码 %d，实际 %d: %v", want, ae.Code, err)
	}
}

func seedSubnetAt(t *testing.T, db *gorm.DB, tenantID, networkID uint64, cidr, gateway string) uint64 {
	t.Helper()
	subnetID := id.Next()
	sub := &entity.SDWANSubnet{
		Base:      entity.Base{ID: subnetID, CreateTime: time.Now()},
		TenantID:  tenantID,
		NetworkID: networkID,
		Name:      "test-subnet",
		CIDR:      cidr,
		Gateway:   gateway,
		Status:    1,
	}
	if err := db.Create(sub).Error; err != nil {
		t.Fatalf("创建测试子网失败: %v", err)
	}
	return subnetID
}

func seedSubnet(t *testing.T, db *gorm.DB, cidr, gateway string) uint64 {
	t.Helper()
	return seedSubnetAt(t, db, testTenantID, testNetworkID, cidr, gateway)
}

// insertAllocation 直接写入一条分配记录，用于构造历史数据（绕过 Manager 校验）。
func insertAllocation(t *testing.T, db *gorm.DB, tenantID, networkID, subnetID, nodeID uint64, ip, status string) {
	t.Helper()
	now := time.Now()
	rec := &entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now},
		TenantID:    tenantID,
		NetworkID:   networkID,
		SubnetID:    subnetID,
		NodeID:      nodeID,
		IP:          ip,
		Status:      status,
		AllocatedAt: now,
	}
	if status == "allocated" || status == "reserved" {
		key := activeKey(subnetID, ip)
		rec.ActiveKey = &key
	}
	if err := db.Create(rec).Error; err != nil {
		t.Fatalf("写入测试分配记录失败: %v", err)
	}
}

func TestIsReserved(t *testing.T) {
	cases := []struct {
		name   string
		prefix string
		addr   string
		want   bool
	}{
		{"24 网络地址", "192.168.1.0/24", "192.168.1.0", true},
		{"24 广播地址", "192.168.1.0/24", "192.168.1.255", true},
		{"24 普通主机", "192.168.1.0/24", "192.168.1.1", false},
		{"24 最后可用主机", "192.168.1.0/24", "192.168.1.254", false},
		{"16 广播地址", "10.0.0.0/16", "10.0.255.255", true},
		{"16 普通主机", "10.0.0.0/16", "10.0.1.1", false},
		{"12 广播地址", "172.16.0.0/12", "172.31.255.255", true},
		{"12 普通主机", "172.16.0.0/12", "172.20.1.1", false},
		{"8 网络地址", "10.0.0.0/8", "10.0.0.0", true},
		{"8 广播地址（uint16 截断回归）", "10.0.0.0/8", "10.255.255.255", true},
		{"8 非广播的 .255.255", "10.0.0.0/8", "10.0.255.255", false},
		{"31 网络地址", "10.0.0.0/31", "10.0.0.0", false}, // RFC 3021：两端均可分配
		{"31 广播地址", "10.0.0.0/31", "10.0.0.1", false},
		{"32 唯一地址", "10.0.0.7/32", "10.0.0.7", false},
		{"IPv6 网络地址", "2001:db8::/64", "2001:db8::", true},
		{"IPv6 主机地址", "2001:db8::/64", "2001:db8::1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefix := netip.MustParsePrefix(tc.prefix).Masked()
			addr := netip.MustParseAddr(tc.addr)
			if got := isReserved(prefix, addr); got != tc.want {
				t.Fatalf("isReserved(%s, %s) = %v，期望 %v", tc.prefix, tc.addr, got, tc.want)
			}
		})
	}
}

func TestHostCount(t *testing.T) {
	cases := []struct {
		prefix string
		want   int
	}{
		{"10.0.0.0/8", 16777214},
		{"10.0.0.0/16", 65534},
		{"10.0.0.0/24", 254},
		{"10.0.0.0/30", 2},
		{"10.0.0.0/31", 2}, // RFC 3021 点对点链路
		{"10.0.0.7/32", 1},
		{"0.0.0.0/0", 4294967294},
		{"2001:db8::/64", -1}, // IPv6 不精确
		{"2001:db8::/126", -1},
	}
	for _, tc := range cases {
		t.Run(tc.prefix, func(t *testing.T) {
			prefix := netip.MustParsePrefix(tc.prefix)
			if got := hostCount(prefix); got != tc.want {
				t.Fatalf("hostCount(%s) = %d，期望 %d", tc.prefix, got, tc.want)
			}
		})
	}
}

func TestFirstFree(t *testing.T) {
	t.Run("跳过网络地址", func(t *testing.T) {
		prefix := netip.MustParsePrefix("10.0.0.0/24").Masked()
		got, err := firstFree(prefix, map[netip.Addr]struct{}{})
		if err != nil {
			t.Fatalf("firstFree 失败: %v", err)
		}
		if want := netip.MustParseAddr("10.0.0.1"); got != want {
			t.Fatalf("首个可用地址 = %s，期望 %s", got, want)
		}
	})

	t.Run("跳过已用地址与网关", func(t *testing.T) {
		prefix := netip.MustParsePrefix("10.0.0.0/24").Masked()
		used := map[netip.Addr]struct{}{
			netip.MustParseAddr("10.0.0.1"): {},
			netip.MustParseAddr("10.0.0.2"): {}, // 模拟网关
		}
		got, err := firstFree(prefix, used)
		if err != nil {
			t.Fatalf("firstFree 失败: %v", err)
		}
		if want := netip.MustParseAddr("10.0.0.3"); got != want {
			t.Fatalf("首个可用地址 = %s，期望 %s", got, want)
		}
	})

	t.Run("耗尽返回 ErrSubnetExhausted", func(t *testing.T) {
		prefix := netip.MustParsePrefix("10.0.0.0/30").Masked()
		used := map[netip.Addr]struct{}{
			netip.MustParseAddr("10.0.0.1"): {},
			netip.MustParseAddr("10.0.0.2"): {},
		}
		_, err := firstFree(prefix, used)
		requireCode(t, err, errs.ErrSubnetExhausted.Code)
	})
}

func TestAllocate(t *testing.T) {
	ctx := context.Background()

	t.Run("首个分配跳过网络地址", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.1.0.0/24", "")
		ip, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 1001)
		if err != nil {
			t.Fatalf("Allocate 失败: %v", err)
		}
		if ip != "10.1.0.1" {
			t.Fatalf("首个分配 = %s，期望 10.1.0.1", ip)
		}
	})

	t.Run("跳过网关并连续递增", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.2.0.0/24", "10.2.0.1")
		first, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 2001)
		if err != nil {
			t.Fatalf("Allocate 失败: %v", err)
		}
		if first != "10.2.0.2" {
			t.Fatalf("首个分配 = %s，期望 10.2.0.2（跳过网络与网关）", first)
		}
		second, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 2002)
		if err != nil {
			t.Fatalf("Allocate 失败: %v", err)
		}
		if second != "10.2.0.3" {
			t.Fatalf("第二个分配 = %s，期望 10.2.0.3", second)
		}
	})

	t.Run("同节点幂等返回同一地址", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.3.0.0/24", "")
		first, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 3001)
		if err != nil {
			t.Fatalf("Allocate 失败: %v", err)
		}
		again, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 3001)
		if err != nil {
			t.Fatalf("重复 Allocate 失败: %v", err)
		}
		if again != first {
			t.Fatalf("重复分配 = %s，期望与首次 %s 相同", again, first)
		}
	})
}

func TestAllocateSpecific(t *testing.T) {
	ctx := context.Background()
	m, db := newTestManager(t)
	subnetID := seedSubnet(t, db, "10.4.0.0/24", "10.4.0.1")

	ip, err := m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4001, "10.4.0.50")
	if err != nil {
		t.Fatalf("静态分配合法地址失败: %v", err)
	}
	if ip != "10.4.0.50" {
		t.Fatalf("静态分配 = %s，期望 10.4.0.50", ip)
	}

	// 缺陷 5：同 (subnet,node) 重复指定同一 IP 应幂等成功。
	if got, err := m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4001, "10.4.0.50"); err != nil || got != "10.4.0.50" {
		t.Fatalf("同节点重复静态分配应幂等成功，实际 got=%s err=%v", got, err)
	}

	// 已分配给其它节点。
	_, err = m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4002, "10.4.0.50")
	requireCode(t, err, errs.ErrIPInUse.Code)

	// 子网外。
	_, err = m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4003, "10.4.1.5")
	requireCode(t, err, errs.ErrIPInvalid.Code)

	// 网络地址、广播地址。
	_, err = m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4003, "10.4.0.0")
	requireCode(t, err, errs.ErrIPInvalid.Code)
	_, err = m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4003, "10.4.0.255")
	requireCode(t, err, errs.ErrIPInvalid.Code)

	// 网关地址。
	_, err = m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4003, "10.4.0.1")
	requireCode(t, err, errs.ErrIPInUse.Code)

	// 非法地址文本。
	_, err = m.AllocateSpecific(ctx, testTenantID, testNetworkID, subnetID, 4003, "not-an-ip")
	requireCode(t, err, errs.ErrIPInvalid.Code)
}

func TestReserve(t *testing.T) {
	ctx := context.Background()

	t.Run("合法预留与重复", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.5.0.0/24", "10.5.0.1")

		if err := m.Reserve(ctx, testTenantID, testNetworkID, subnetID, "10.5.0.100", "VIP"); err != nil {
			t.Fatalf("合法预留失败: %v", err)
		}
		var rec entity.SDWANIPAllocation
		if err := db.Where("subnet_id = ? AND ip = ? AND status = ?", subnetID, "10.5.0.100", "reserved").First(&rec).Error; err != nil {
			t.Fatalf("未找到预留记录: %v", err)
		}
		if rec.Remark != "VIP" {
			t.Fatalf("预留备注 = %q，期望 VIP", rec.Remark)
		}

		// 缺陷 3：重复预留同一地址应报错。
		err := m.Reserve(ctx, testTenantID, testNetworkID, subnetID, "10.5.0.100", "重复")
		requireCode(t, err, errs.ErrIPInUse.Code)
	})

	t.Run("非法地址", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.6.0.0/24", "10.6.0.1")

		cases := []struct {
			name string
			ip   string
			code int
		}{
			{"子网外", "10.6.1.5", errs.ErrIPInvalid.Code},
			{"网络地址", "10.6.0.0", errs.ErrIPInvalid.Code},
			{"广播地址", "10.6.0.255", errs.ErrIPInvalid.Code},
			{"网关地址", "10.6.0.1", errs.ErrIPInUse.Code},
			{"非法文本", "bad-ip", errs.ErrIPInvalid.Code},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := m.Reserve(ctx, testTenantID, testNetworkID, subnetID, tc.ip, "")
				requireCode(t, err, tc.code)
			})
		}
	})

	t.Run("预留地址不会被动态分配", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.7.0.0/24", "")
		if err := m.Reserve(ctx, testTenantID, testNetworkID, subnetID, "10.7.0.1", ""); err != nil {
			t.Fatalf("预留失败: %v", err)
		}
		ip, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 7001)
		if err != nil {
			t.Fatalf("Allocate 失败: %v", err)
		}
		if ip != "10.7.0.2" {
			t.Fatalf("动态分配 = %s，期望跳过预留地址 10.7.0.2", ip)
		}
	})
}

func TestRelease(t *testing.T) {
	ctx := context.Background()
	m, db := newTestManager(t)
	subnetID := seedSubnet(t, db, "10.8.0.0/24", "")

	first, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 8001)
	if err != nil {
		t.Fatalf("Allocate 失败: %v", err)
	}
	if err := m.Release(ctx, subnetID, 8001); err != nil {
		t.Fatalf("Release 失败: %v", err)
	}

	var released int64
	if err := db.Model(&entity.SDWANIPAllocation{}).
		Where("subnet_id = ? AND node_id = ? AND status = ?", subnetID, 8001, "released").
		Count(&released).Error; err != nil {
		t.Fatalf("统计释放记录失败: %v", err)
	}
	if released != 1 {
		t.Fatalf("释放记录数 = %d，期望 1", released)
	}

	// 释放后活跃唯一键必须置 NULL，否则同 IP 无法复用。
	var releasedRec entity.SDWANIPAllocation
	if err := db.Where("subnet_id = ? AND node_id = ? AND status = ?", subnetID, 8001, "released").
		First(&releasedRec).Error; err != nil {
		t.Fatalf("查询释放记录失败: %v", err)
	}
	if releasedRec.ActiveKey != nil {
		t.Fatalf("释放后 active_key 应为 NULL，实际 %q", *releasedRec.ActiveKey)
	}

	// 释放后同一 IP 可再次分配。
	again, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 8001)
	if err != nil {
		t.Fatalf("释放后重新分配失败: %v", err)
	}
	if again != first {
		t.Fatalf("释放后重新分配 = %s，期望复用 %s", again, first)
	}

	var activeRec entity.SDWANIPAllocation
	if err := db.Where("subnet_id = ? AND node_id = ? AND status = ?", subnetID, 8001, "allocated").
		First(&activeRec).Error; err != nil {
		t.Fatalf("查询重新分配记录失败: %v", err)
	}
	if activeRec.ActiveKey == nil || *activeRec.ActiveKey != activeKey(subnetID, first) {
		t.Fatalf("重新分配 active_key 不正确: %v，期望 %q", activeRec.ActiveKey, activeKey(subnetID, first))
	}
}

func TestActiveKeyUnique(t *testing.T) {
	ctx := context.Background()

	t.Run("直接创建重复活跃 active_key 触发唯一冲突", func(t *testing.T) {
		_, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.15.0.0/24", "")
		now := time.Now()
		key := activeKey(subnetID, "10.15.0.5")
		newRec := func(nodeID uint64) *entity.SDWANIPAllocation {
			return &entity.SDWANIPAllocation{
				Base:        entity.Base{ID: id.Next(), CreateTime: now},
				TenantID:    testTenantID,
				NetworkID:   testNetworkID,
				SubnetID:    subnetID,
				NodeID:      nodeID,
				IP:          "10.15.0.5",
				Status:      "allocated",
				AllocatedAt: now,
				ActiveKey:   &key,
			}
		}
		if err := db.Create(newRec(42)).Error; err != nil {
			t.Fatalf("首次创建失败: %v", err)
		}
		err := db.Create(newRec(42)).Error
		if err == nil {
			t.Fatal("重复活跃 active_key 应触发唯一索引冲突")
		}
		if !isActiveKeyConflict(err) {
			t.Fatalf("唯一冲突未被识别: %v", err)
		}
	})

	t.Run("冲突回读：同节点幂等、异节点 ErrIPInUse", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.16.0.0/24", "")
		now := time.Now()
		key := activeKey(subnetID, "10.16.0.5")

		existing := &entity.SDWANIPAllocation{
			Base:        entity.Base{ID: id.Next(), CreateTime: now},
			TenantID:    testTenantID,
			NetworkID:   testNetworkID,
			SubnetID:    subnetID,
			NodeID:      42,
			IP:          "10.16.0.5",
			Status:      "allocated",
			AllocatedAt: now,
			ActiveKey:   &key,
		}
		if err := db.Create(existing).Error; err != nil {
			t.Fatalf("写入已占用记录失败: %v", err)
		}

		dup := func(nodeID uint64) *entity.SDWANIPAllocation {
			return &entity.SDWANIPAllocation{
				Base:        entity.Base{ID: id.Next(), CreateTime: now},
				TenantID:    testTenantID,
				NetworkID:   testNetworkID,
				SubnetID:    subnetID,
				NodeID:      nodeID,
				IP:          "10.16.0.5",
				Status:      "allocated",
				AllocatedAt: now,
				ActiveKey:   &key,
			}
		}

		// 同节点：按幂等语义返回原地址。
		got, err := m.createAllocation(ctx, dup(42))
		if err != nil {
			t.Fatalf("同节点冲突应幂等成功，实际错误: %v", err)
		}
		if got != "10.16.0.5" {
			t.Fatalf("同节点冲突回读 = %s，期望 10.16.0.5", got)
		}

		// 异节点：映射为 ErrIPInUse(70007)。
		_, err = m.createAllocation(ctx, dup(43))
		requireCode(t, err, errs.ErrIPInUse.Code)
	})
}

func TestReleaseByNode(t *testing.T) {
	ctx := context.Background()
	m, db := newTestManager(t)
	subnetA := seedSubnet(t, db, "10.9.0.0/24", "")
	subnetB := seedSubnet(t, db, "10.9.1.0/24", "")

	ipA, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetA, 9001)
	if err != nil {
		t.Fatalf("子网 A 分配失败: %v", err)
	}
	ipB, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetB, 9001)
	if err != nil {
		t.Fatalf("子网 B 分配失败: %v", err)
	}

	if err := m.ReleaseByNode(ctx, testNetworkID, 9001); err != nil {
		t.Fatalf("ReleaseByNode 失败: %v", err)
	}

	var remain int64
	if err := db.Model(&entity.SDWANIPAllocation{}).
		Where("network_id = ? AND node_id = ? AND status = ?", testNetworkID, 9001, "allocated").
		Count(&remain).Error; err != nil {
		t.Fatalf("统计剩余分配失败: %v", err)
	}
	if remain != 0 {
		t.Fatalf("ReleaseByNode 后仍有 %d 条 allocated 记录", remain)
	}

	// 两个子网中的地址均可重新分配。
	againA, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetA, 9001)
	if err != nil {
		t.Fatalf("子网 A 重新分配失败: %v", err)
	}
	againB, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetB, 9001)
	if err != nil {
		t.Fatalf("子网 B 重新分配失败: %v", err)
	}
	if againA != ipA || againB != ipB {
		t.Fatalf("重新分配地址不一致: A %s/%s, B %s/%s", againA, ipA, againB, ipB)
	}
}

func TestUsage(t *testing.T) {
	ctx := context.Background()

	t.Run("基础统计与网关扣除", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.10.0.0/24", "10.10.0.1")

		u, err := m.Usage(ctx, subnetID)
		if err != nil {
			t.Fatalf("Usage 失败: %v", err)
		}
		// Total 为可用主机数；网关未被显式预留，但仍不应计入 Free。
		if u.Total != 254 || u.Used != 0 || u.Reserved != 0 || u.Free != 253 {
			t.Fatalf("初始用量 = %+v，期望 Total=254 Used=0 Reserved=0 Free=253", u)
		}

		if _, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 10001); err != nil {
			t.Fatalf("Allocate 失败: %v", err)
		}
		if _, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 10002); err != nil {
			t.Fatalf("Allocate 失败: %v", err)
		}
		if err := m.Reserve(ctx, testTenantID, testNetworkID, subnetID, "10.10.0.100", ""); err != nil {
			t.Fatalf("Reserve 失败: %v", err)
		}

		u, err = m.Usage(ctx, subnetID)
		if err != nil {
			t.Fatalf("Usage 失败: %v", err)
		}
		if u.Total != 254 || u.Used != 2 || u.Reserved != 1 || u.Free != 250 {
			t.Fatalf("分配后用量 = %+v，期望 Total=254 Used=2 Reserved=1 Free=250", u)
		}
		if u.Free < 0 {
			t.Fatalf("Free 不应为负: %d", u.Free)
		}
	})

	t.Run("网关已显式预留时不重复扣减", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.11.0.0/24", "10.11.0.1")
		insertAllocation(t, db, testTenantID, testNetworkID, subnetID, 0, "10.11.0.1", "reserved")

		u, err := m.Usage(ctx, subnetID)
		if err != nil {
			t.Fatalf("Usage 失败: %v", err)
		}
		if u.Reserved != 1 || u.Free != 253 {
			t.Fatalf("用量 = %+v，期望 Reserved=1 Free=253（网关只扣一次）", u)
		}
	})

	t.Run("Free 下限为 0", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "10.12.0.0/30", "")
		for _, ip := range []string{"10.12.0.1", "10.12.0.2", "10.12.0.3"} {
			insertAllocation(t, db, testTenantID, testNetworkID, subnetID, 0, ip, "allocated")
		}

		u, err := m.Usage(ctx, subnetID)
		if err != nil {
			t.Fatalf("Usage 失败: %v", err)
		}
		if u.Total != 2 || u.Free != 0 {
			t.Fatalf("用量 = %+v，期望 Total=2 Free=0", u)
		}
	})

	t.Run("IPv6 不精确时 Total/Free 为 -1", func(t *testing.T) {
		m, db := newTestManager(t)
		subnetID := seedSubnet(t, db, "2001:db8::/64", "")

		u, err := m.Usage(ctx, subnetID)
		if err != nil {
			t.Fatalf("Usage 失败: %v", err)
		}
		if u.Total != -1 || u.Free != -1 {
			t.Fatalf("用量 = %+v，期望 Total=-1 Free=-1", u)
		}
	})
}

func TestSubnetExhausted(t *testing.T) {
	ctx := context.Background()
	m, db := newTestManager(t)
	subnetID := seedSubnet(t, db, "10.13.0.0/30", "")

	first, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 13001)
	if err != nil {
		t.Fatalf("首次分配失败: %v", err)
	}
	second, err := m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 13002)
	if err != nil {
		t.Fatalf("第二次分配失败: %v", err)
	}
	if first != "10.13.0.1" || second != "10.13.0.2" {
		t.Fatalf("分配地址 = %s/%s，期望 10.13.0.1/10.13.0.2", first, second)
	}

	_, err = m.Allocate(ctx, testTenantID, testNetworkID, subnetID, 13003)
	requireCode(t, err, errs.ErrSubnetExhausted.Code)
}

func TestLoadSubnetTenantIsolation(t *testing.T) {
	ctx := context.Background()
	m, db := newTestManager(t)
	subnetID := seedSubnetAt(t, db, 1, 10, "10.14.0.0/24", "")

	// 租户不匹配。
	_, err := m.Allocate(ctx, 2, testNetworkID, subnetID, 14001)
	requireCode(t, err, errs.ErrSubnetNotFound.Code)

	_, err = m.AllocateSpecific(ctx, 2, testNetworkID, subnetID, 14001, "10.14.0.5")
	requireCode(t, err, errs.ErrSubnetNotFound.Code)

	err = m.Reserve(ctx, 2, testNetworkID, subnetID, "10.14.0.6", "")
	requireCode(t, err, errs.ErrSubnetNotFound.Code)

	// 网络不匹配。
	_, err = m.Allocate(ctx, 1, 11, subnetID, 14001)
	requireCode(t, err, errs.ErrSubnetNotFound.Code)
}

// TestWithTx 验证 WithTx 返回的 Manager 绑定到调用方事务：
// 回滚后分配不可见，提交后可见；副本与源 Manager 共享同一把锁互斥量。
func TestWithTx(t *testing.T) {
	ctx := context.Background()
	m, db := newTestManager(t)
	subnetID := seedSubnet(t, db, "10.15.0.0/24", "")

	countAllocations := func() int64 {
		t.Helper()
		var n int64
		if err := db.Model(&entity.SDWANIPAllocation{}).Count(&n).Error; err != nil {
			t.Fatalf("统计分配记录失败: %v", err)
		}
		return n
	}

	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("开启事务失败: %v", tx.Error)
	}
	txMgr := m.WithTx(tx)
	if txMgr.mu != m.mu {
		t.Fatal("WithTx 应共享同一把锁互斥量")
	}
	if txMgr.locks == nil {
		t.Fatal("WithTx 应共享同一张锁表")
	}
	if _, err := txMgr.Allocate(ctx, testTenantID, testNetworkID, subnetID, 15001); err != nil {
		t.Fatalf("事务内分配失败: %v", err)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatalf("回滚失败: %v", err)
	}
	if n := countAllocations(); n != 0 {
		t.Fatalf("回滚后不应留下分配记录，实际 %d", n)
	}

	tx = db.Begin()
	if tx.Error != nil {
		t.Fatalf("开启事务失败: %v", tx.Error)
	}
	ip, err := m.WithTx(tx).Allocate(ctx, testTenantID, testNetworkID, subnetID, 15002)
	if err != nil {
		t.Fatalf("事务内分配失败: %v", err)
	}
	if ip != "10.15.0.1" {
		t.Fatalf("分配 = %s，期望 10.15.0.1（回滚的地址应可复用）", ip)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("提交失败: %v", err)
	}
	if n := countAllocations(); n != 1 {
		t.Fatalf("提交后应有 1 条分配记录，实际 %d", n)
	}
}
