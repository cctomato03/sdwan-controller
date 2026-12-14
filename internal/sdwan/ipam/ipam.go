// Package ipam 虚拟网络地址分配（IP Address Management）。
//
// 地址池来源为 sdwan_subnet.cidr，已分配记录存放于 sdwan_ip_allocation。
// 分配时排除：网络地址、广播地址（IPv4）、子网网关、已分配/保留地址。
//
// 并发模型：进程内按「网络 + 子网」加锁；跨实例的一致性由控制面主控（HA Leader）
// 串行分配保证——非主控实例的写请求会被路由到主控（见 internal/sdwan/ha）。
package ipam

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// maxScan 单次分配最多扫描的主机地址数，防止超大网段（如 /8）退化为长时间遍历。
const maxScan = 1 << 20

// activeStatuses 视为“占用”的分配状态。
var activeStatuses = []string{"allocated", "reserved"}

// activeKey 生成活跃占用唯一键 "subnet_id:ip"。
//
// 该值只在 allocated/reserved 记录上写入，释放时置 NULL；数据库唯一索引
// uk_sdwan_ip_allocation_active_key 依赖它兜底多实例并发下的唯一性。
func activeKey(subnetID uint64, ip string) string {
	return fmt.Sprintf("%d:%s", subnetID, ip)
}

// isActiveKeyConflict 识别 active_key 唯一索引冲突（SQLite / MySQL 文案兼容）。
func isActiveKeyConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "duplicated key") ||
		strings.Contains(msg, "unique constraint")
}

// Manager 地址分配器。
//
// mu 与 locks 是实例级共享状态；WithTx 返回的副本与源 Manager 共用同一把互斥量
// 和同一张锁表，保证事务内的分配与进程内其它分配仍然串行。
type Manager struct {
	db    *gorm.DB
	mu    *sync.Mutex
	locks map[string]*sync.Mutex
}

// New 创建地址分配器。
func New(db *gorm.DB) *Manager {
	return &Manager{db: db, mu: &sync.Mutex{}, locks: make(map[string]*sync.Mutex)}
}

// WithTx 返回一个绑定到给定事务的 Manager，与源 Manager 共享同一把锁表。
//
// 仅替换 db，使分配/释放操作落在调用方事务内；锁互斥量必须共享，
// 否则各副本会以不同的互斥量保护同一张 map，产生数据竞争。
func (m *Manager) WithTx(tx *gorm.DB) *Manager {
	return &Manager{db: tx, mu: m.mu, locks: m.locks}
}

func (m *Manager) lock(networkID, subnetID uint64) func() {
	key := fmt.Sprintf("%d:%d", networkID, subnetID)
	m.mu.Lock()
	l, ok := m.locks[key]
	if !ok {
		l = &sync.Mutex{}
		m.locks[key] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// Allocate 为节点在指定子网中分配下一个可用虚拟 IP，并写入分配记录。
//
// 若该节点在此子网已有未释放的分配，直接返回原地址（幂等）。
func (m *Manager) Allocate(ctx context.Context, tenantID, networkID, subnetID, nodeID uint64) (string, error) {
	unlock := m.lock(networkID, subnetID)
	defer unlock()

	subnet, err := m.loadSubnet(ctx, tenantID, networkID, subnetID)
	if err != nil {
		return "", err
	}

	// 幂等：节点已在该子网持有地址
	var existing entity.SDWANIPAllocation
	err = m.db.WithContext(ctx).
		Where("subnet_id = ? AND node_id = ? AND status IN ?", subnetID, nodeID, []string{"allocated", "reserved"}).
		First(&existing).Error
	if err == nil {
		return existing.IP, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", errs.ErrDB.WithErr(err)
	}

	prefix, err := netip.ParsePrefix(strings.TrimSpace(subnet.CIDR))
	if err != nil {
		return "", errs.InvalidErr(fmt.Errorf("子网 CIDR 非法: %w", err))
	}
	prefix = prefix.Masked()

	used, err := m.usedSet(ctx, subnetID)
	if err != nil {
		return "", err
	}
	// 网关地址永远保留
	if gw := strings.TrimSpace(subnet.Gateway); gw != "" {
		if a, err := netip.ParseAddr(gw); err == nil {
			used[a.Unmap()] = struct{}{}
		}
	}

	candidate, err := firstFree(prefix, used)
	if err != nil {
		return "", err
	}

	now := time.Now()
	key := activeKey(subnetID, candidate.String())
	alloc := &entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now},
		TenantID:    tenantID,
		NetworkID:   networkID,
		SubnetID:    subnetID,
		NodeID:      nodeID,
		IP:          candidate.String(),
		Status:      "allocated",
		AllocatedAt: now,
		ActiveKey:   &key,
	}
	return m.createAllocation(ctx, alloc)
}

// AllocateSpecific 为节点分配指定 IP（静态分配），要求地址在子网内且未被占用。
func (m *Manager) AllocateSpecific(ctx context.Context, tenantID, networkID, subnetID, nodeID uint64, ip string) (string, error) {
	unlock := m.lock(networkID, subnetID)
	defer unlock()

	subnet, err := m.loadSubnet(ctx, tenantID, networkID, subnetID)
	if err != nil {
		return "", err
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(subnet.CIDR))
	if err != nil {
		return "", errs.InvalidErr(fmt.Errorf("子网 CIDR 非法: %w", err))
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", errs.ErrIPInvalid
	}
	addr = addr.Unmap()
	if !prefix.Masked().Contains(addr) || isReserved(prefix.Masked(), addr) {
		return "", errs.ErrIPInvalid
	}
	if gw := strings.TrimSpace(subnet.Gateway); gw != "" {
		if a, err := netip.ParseAddr(gw); err == nil && a.Unmap() == addr {
			return "", errs.ErrIPInUse
		}
	}

	// 占用检查：同 (subnet,node) 已持有同一地址时幂等返回成功；
	// 已被其它节点（或其它用途）占用则报错。
	var existing entity.SDWANIPAllocation
	qerr := m.db.WithContext(ctx).
		Where("subnet_id = ? AND ip = ? AND status IN ?", subnetID, addr.String(), activeStatuses).
		First(&existing).Error
	if qerr == nil {
		if existing.NodeID == nodeID && existing.IP == addr.String() {
			return existing.IP, nil
		}
		return "", errs.ErrIPInUse
	}
	if !errors.Is(qerr, gorm.ErrRecordNotFound) {
		return "", errs.ErrDB.WithErr(qerr)
	}

	now := time.Now()
	key := activeKey(subnetID, addr.String())
	alloc := &entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now},
		TenantID:    tenantID,
		NetworkID:   networkID,
		SubnetID:    subnetID,
		NodeID:      nodeID,
		IP:          addr.String(),
		Status:      "allocated",
		AllocatedAt: now,
		ActiveKey:   &key,
	}
	return m.createAllocation(ctx, alloc)
}

// createAllocation 写入分配记录；若 active_key 唯一索引冲突，回读活跃行：
// 同节点且状态为 allocated/reserved 时按幂等语义返回原地址，否则 ErrIPInUse。
func (m *Manager) createAllocation(ctx context.Context, alloc *entity.SDWANIPAllocation) (string, error) {
	if err := m.db.WithContext(ctx).Create(alloc).Error; err != nil {
		if isActiveKeyConflict(err) {
			return m.resolveActiveKeyConflict(ctx, alloc.SubnetID, alloc.NodeID, alloc.IP)
		}
		return "", errs.ErrDB.WithErr(err)
	}
	return alloc.IP, nil
}

func (m *Manager) resolveActiveKeyConflict(ctx context.Context, subnetID, nodeID uint64, ip string) (string, error) {
	var existing entity.SDWANIPAllocation
	err := m.db.WithContext(ctx).
		Where("active_key = ? AND status IN ?", activeKey(subnetID, ip), activeStatuses).
		First(&existing).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errs.ErrIPInUse
		}
		return "", errs.ErrDB.WithErr(err)
	}
	if existing.NodeID == nodeID && (existing.Status == "allocated" || existing.Status == "reserved") {
		return existing.IP, nil
	}
	return "", errs.ErrIPInUse
}

// Reserve 预留地址（不绑定节点），用于网关、VIP、平台设备等。
//
// 要求地址属于 (tenant, network) 下的该子网，且不是网络地址、广播地址、网关，
// 也未被其它分配/预留占用。
func (m *Manager) Reserve(ctx context.Context, tenantID, networkID, subnetID uint64, ip, remark string) error {
	unlock := m.lock(networkID, subnetID)
	defer unlock()

	subnet, err := m.loadSubnet(ctx, tenantID, networkID, subnetID)
	if err != nil {
		return err
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(subnet.CIDR))
	if err != nil {
		return errs.InvalidErr(fmt.Errorf("子网 CIDR 非法: %w", err))
	}
	prefix = prefix.Masked()

	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return errs.ErrIPInvalid
	}
	addr = addr.Unmap()
	if !prefix.Contains(addr) || isReserved(prefix, addr) {
		return errs.ErrIPInvalid
	}
	if gw := strings.TrimSpace(subnet.Gateway); gw != "" {
		if a, err := netip.ParseAddr(gw); err == nil && a.Unmap() == addr {
			return errs.ErrIPInUse
		}
	}

	var count int64
	if err := m.db.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("subnet_id = ? AND ip = ? AND status IN ?", subnetID, addr.String(), activeStatuses).
		Count(&count).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if count > 0 {
		return errs.ErrIPInUse
	}

	now := time.Now()
	key := activeKey(subnetID, addr.String())
	alloc := &entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now, Remark: remark},
		TenantID:    tenantID,
		NetworkID:   networkID,
		SubnetID:    subnetID,
		IP:          addr.String(),
		Status:      "reserved",
		AllocatedAt: now,
		ActiveKey:   &key,
	}
	if err := m.db.WithContext(ctx).Create(alloc).Error; err != nil {
		if isActiveKeyConflict(err) {
			// 预留不绑定节点，重复活跃占用不视为幂等成功。
			return errs.ErrIPInUse
		}
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// Release 释放节点在指定子网中的地址。
func (m *Manager) Release(ctx context.Context, subnetID, nodeID uint64) error {
	now := time.Now()
	res := m.db.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("subnet_id = ? AND node_id = ? AND status = ?", subnetID, nodeID, "allocated").
		Updates(map[string]any{"status": "released", "released_at": now, "active_key": nil, "update_time": now})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	return nil
}

// ReleaseByNode 释放节点在所有子网中的地址（节点退网/销毁时调用）。
func (m *Manager) ReleaseByNode(ctx context.Context, networkID, nodeID uint64) error {
	now := time.Now()
	res := m.db.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("network_id = ? AND node_id = ? AND status = ?", networkID, nodeID, "allocated").
		Updates(map[string]any{"status": "released", "released_at": now, "active_key": nil, "update_time": now})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	return nil
}

// Usage 统计子网地址使用情况。
type Usage struct {
	SubnetID uint64 `json:"subnetId,string"`
	CIDR     string `json:"cidr"`
	Total    int    `json:"total"`
	Used     int    `json:"used"`
	Reserved int    `json:"reserved"`
	Free     int    `json:"free"`
}

// Usage 返回子网使用率。
func (m *Manager) Usage(ctx context.Context, subnetID uint64) (Usage, error) {
	var sub entity.SDWANSubnet
	if err := m.db.WithContext(ctx).First(&sub, subnetID).Error; err != nil {
		return Usage{}, errs.ErrSubnetNotFound.WithErr(err)
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(sub.CIDR))
	if err != nil {
		return Usage{}, errs.InvalidErr(err)
	}
	total := hostCount(prefix)
	var allocated, reserved int64
	if err := m.db.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("subnet_id = ? AND status = ?", subnetID, "allocated").Count(&allocated).Error; err != nil {
		return Usage{}, errs.ErrDB.WithErr(err)
	}
	if err := m.db.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("subnet_id = ? AND status = ?", subnetID, "reserved").Count(&reserved).Error; err != nil {
		return Usage{}, errs.ErrDB.WithErr(err)
	}
	u := Usage{SubnetID: subnetID, CIDR: sub.CIDR, Total: total, Used: int(allocated), Reserved: int(reserved)}
	// Total 为 -1 表示网段过大/IPv6，Free 同样无法精确计算。
	if total < 0 {
		u.Free = -1
		return u, nil
	}
	u.Free = total - u.Used - u.Reserved
	// 网关地址始终不可分配：若它没有显式出现在 allocated/reserved 记录中，额外扣减 1。
	if gw := strings.TrimSpace(sub.Gateway); gw != "" {
		if a, err := netip.ParseAddr(gw); err == nil {
			a = a.Unmap()
			if prefix.Masked().Contains(a) {
				var ips []string
				if err := m.db.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
					Where("subnet_id = ? AND status IN ?", subnetID, activeStatuses).
					Pluck("ip", &ips).Error; err != nil {
					return Usage{}, errs.ErrDB.WithErr(err)
				}
				recorded := false
				for _, s := range ips {
					if v, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil && v.Unmap() == a {
						recorded = true
						break
					}
				}
				if !recorded {
					u.Free--
				}
			}
		}
	}
	if u.Free < 0 {
		u.Free = 0
	}
	return u, nil
}

func (m *Manager) loadSubnet(ctx context.Context, tenantID, networkID, subnetID uint64) (*entity.SDWANSubnet, error) {
	var sub entity.SDWANSubnet
	q := m.db.WithContext(ctx).Where("id = ? AND network_id = ?", subnetID, networkID)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if err := q.First(&sub).Error; err != nil {
		return nil, errs.ErrSubnetNotFound.WithErr(err)
	}
	return &sub, nil
}

func (m *Manager) usedSet(ctx context.Context, subnetID uint64) (map[netip.Addr]struct{}, error) {
	var ips []string
	if err := m.db.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("subnet_id = ? AND status IN ?", subnetID, []string{"allocated", "reserved"}).
		Pluck("ip", &ips).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	used := make(map[netip.Addr]struct{}, len(ips))
	for _, s := range ips {
		if a, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
			used[a.Unmap()] = struct{}{}
		}
	}
	return used, nil
}

// hostCount 返回可用主机数（IPv4 排除网络/广播地址）。
//
// 约定：
//   - 前缀 < /31 时可用主机数为 2^(32-bits) - 2（排除网络与广播地址）；
//   - /31 为 RFC 3021 点对点链路，两个地址均可用；
//   - /32 只有一个地址；
//   - IPv6 或主机位数 >63 时返回 -1，表示“过大/不精确”，避免 int 溢出。
func hostCount(p netip.Prefix) int {
	if !p.Addr().Is4() {
		return -1
	}
	hostBits := 32 - p.Bits()
	if hostBits > 63 {
		return -1
	}
	switch {
	case hostBits >= 2:
		return (1 << hostBits) - 2
	case hostBits == 1: // /31，RFC 3021
		return 2
	default: // /32
		return 1
	}
}

// isReserved 判断地址是否为子网保留地址（IPv4 网络地址/广播地址；IPv6 仅网络地址）。
func isReserved(p netip.Prefix, a netip.Addr) bool {
	if !a.Is4() {
		return a == p.Addr()
	}
	// /31（RFC 3021 点对点）与 /32（单主机）没有网络/广播地址概念，
	// 全部地址可分配，必须与 hostCount 的语义保持一致。
	if p.Bits() >= 31 {
		return false
	}
	b := a.As4()
	base := p.Addr().As4()
	baseV := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	bV := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	// 网络地址
	if bV == baseV {
		return true
	}
	// 广播地址：主机位全 1。使用 uint64 计算掩码，避免 /8 等短前缀下
	// 1<<hostBits 超出 uint16 被截断为 0 的错误。
	hostBits := 32 - p.Bits()
	if hostBits > 0 {
		mask := uint32(uint64(1)<<uint(hostBits) - 1)
		if bV == baseV|mask {
			return true
		}
	}
	return false
}

// firstFree 从子网起始地址开始寻找第一个未使用的主机地址。
func firstFree(p netip.Prefix, used map[netip.Addr]struct{}) (netip.Addr, error) {
	cur := p.Addr()
	scanned := 0
	for p.Contains(cur) {
		scanned++
		if scanned > maxScan {
			return netip.Addr{}, errs.ErrSubnetExhausted.WithErr(fmt.Errorf("扫描超过 %d 个地址仍未找到可用地址", maxScan))
		}
		if !isReserved(p, cur) {
			if _, ok := used[cur]; !ok {
				return cur, nil
			}
		}
		next := cur.Next()
		if !next.IsValid() {
			break
		}
		cur = next
	}
	return netip.Addr{}, errs.ErrSubnetExhausted
}
