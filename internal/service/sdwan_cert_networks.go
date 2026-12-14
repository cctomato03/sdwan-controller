package service

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/slackhq/nebula/cert"
	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// sdwanCertNetworks 计算节点数据面证书的 networks 列表。
//
// Nebula 的 myVpnAddrsTable 会把证书中每个网络的 Addr() 按 /32 插入
// （nebula pki.go），握手校验对端证书的每个 network 执行
// myVpnAddrsTable.Contains(network.Addr())，命中即判定
// “Refusing to handshake with myself” 并拒绝建链。因此证书里只能出现
// 本节点自身的地址形式条目：
//
//  1. 节点 VIP，以 /32 声明（节点身份）；
//  2. 网络网段，以 “VIP/网络掩码位长” 声明（如 10.88.0.2/16）。掩码范围
//     仍完整覆盖整个网络，tun.routes 的包含校验（overlay/route.go 按
//     掩码范围比较）不受影响；而各节点的 Addr() 互不相同，不再触发自拒。
//
// 子网条目不再写入证书：其 Addr() 在多节点间会碰撞，且网络级前缀的掩码
// 范围已覆盖全部网内子网，最小授权实际由 tun.routes（由
// sdwanNodeCertSubnetCIDRs 过滤后的子网生成）承载。子网仍逐个做合法性与
// 归属校验——发布路径虽已校验，这里保留最后一道防线，避免脏数据签出
// 不可用的证书。
//
// 返回顺序：VIP /32 在前（节点身份），其后为 VIP/网络位长；网络前缀若
// 本身是主机形式（等价于 VIP）则去重，只保留一条。
func sdwanCertNetworks(vip, networkCIDR string, subnetCIDRs []string) ([]string, error) {
	addr, err := parseSDWANVIP(vip)
	if err != nil {
		return nil, err
	}
	vipPrefix := netip.PrefixFrom(addr, addr.BitLen())

	netPrefix, err := netip.ParsePrefix(strings.TrimSpace(networkCIDR))
	if err != nil {
		return nil, errs.InvalidErr(fmt.Errorf("网络网段非法 %q: %w", networkCIDR, err))
	}
	netPrefix = netPrefix.Masked()
	if !netPrefix.Contains(addr) {
		return nil, errs.InvalidErr(fmt.Errorf("虚拟 IP %s 不在网络网段 %s 内", addr, netPrefix))
	}
	// 网络网段以 VIP/网络掩码位长 声明：保留 VIP 主机地址，避免各节点
	// Addr() 相同触发自拒。
	netWithHost := netip.PrefixFrom(addr, netPrefix.Bits())

	out := make([]string, 0, 2)
	out = append(out, vipPrefix.String())
	if netWithHost.String() != vipPrefix.String() {
		out = append(out, netWithHost.String())
	}

	sort.Strings(subnetCIDRs)
	for _, raw := range subnetCIDRs {
		cidr := strings.TrimSpace(raw)
		if cidr == "" {
			continue
		}
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, errs.InvalidErr(fmt.Errorf("子网网段非法 %q: %w", cidr, err))
		}
		p = p.Masked()
		if !sdwanPrefixWithin(p, netPrefix) {
			return nil, errs.InvalidErr(fmt.Errorf("子网网段 %s 不在网络网段 %s 内", p, netPrefix))
		}
	}
	return out, nil
}

// sdwanCertNetworkPrefixes 返回 sdwanCertNetworks 的 netip.Prefix 形式，
// 用于在配置构建期校验 tun.routes 是否被证书覆盖。
func sdwanCertNetworkPrefixes(vip, networkCIDR string, subnetCIDRs []string) ([]netip.Prefix, error) {
	list, err := sdwanCertNetworks(vip, networkCIDR, subnetCIDRs)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Prefix, 0, len(list))
	for _, cidr := range list {
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, errs.InvalidErr(fmt.Errorf("证书网段非法 %q: %w", cidr, err))
		}
		out = append(out, p)
	}
	return out, nil
}

// sdwanCertCovers 判断证书网段集合中是否存在某一网段完整包含 route。
// 与 Nebula 运行时的判定一致：routes 必须被某一条 vpn.networks 覆盖。
func sdwanCertCovers(certNetworks []string, route netip.Prefix) bool {
	route = route.Masked()
	for _, cidr := range certNetworks {
		cover, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err != nil {
			continue
		}
		if sdwanPrefixWithin(route, cover.Masked()) {
			return true
		}
	}
	return false
}

// sdwanNodeCertSubnetCIDRs 计算该节点可获授权的已发布子网网段（最小授权）：
// 其它节点独占绑定的子网不下发，避免节点获知其无权访问的网段。
func (s *Service) sdwanNodeCertSubnetCIDRs(ctx context.Context, tx *gorm.DB, tenantID, networkID, nodeID uint64) ([]string, error) {
	var subs []entity.SDWANSubnet
	err := tx.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND published = ? AND status = ?", tenantID, networkID, true, 1).
		Find(&subs).Error
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if len(subs) == 0 {
		return nil, nil
	}
	ids := make([]uint64, 0, len(subs))
	index := make(map[uint64]int, len(subs))
	rows := make([]sdwanSubnetBindingRow, 0, len(subs))
	for i, sub := range subs {
		ids = append(ids, sub.ID)
		index[sub.ID] = i
		rows = append(rows, sdwanSubnetBindingRow{CIDR: sub.CIDR})
	}

	var binds []entity.SDWANNodeNetwork
	err = tx.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND subnet_id IN ?", tenantID, networkID, ids).
		Find(&binds).Error
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	for _, b := range binds {
		i, ok := index[b.SubnetID]
		if !ok || b.NodeID == 0 {
			continue
		}
		rows[i].BoundNodes = append(rows[i].BoundNodes, b.NodeID)
	}
	return sdwanNodeSubnetCIDRs(rows, nodeID), nil
}

// sdwanNodeExpectedCertNetworks 推导节点在某网络的数据面证书应声明的网段集合。
//
// 审批签发、配置构建、入网领取时的证书网段协商三条路径共用此函数，保证
// 证书 networks 与 tun.routes 永远同源：VIP /32 + 网络网段 + 该节点可用的已发布子网。
func (s *Service) sdwanNodeExpectedCertNetworks(ctx context.Context, tx *gorm.DB, tenantID, networkID, nodeID uint64) ([]string, error) {
	net, err := loadSDWANNetworkTx(ctx, tx, tenantID, networkID)
	if err != nil {
		return nil, err
	}
	// 必须读取绑定上的虚拟 IP：直接构造空绑定会回退到 IPAM 分配记录，而审批时
	// 自动分配地址往往只写绑定字段，回退查询会得到空值——那样配置构建会把它当成
	// “无需数据面证书”静默通过，实际连接却被 Nebula 以证书网段不符拒绝。
	var binding entity.SDWANNodeNetwork
	qerr := tx.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
		Take(&binding).Error
	if qerr != nil && !errors.Is(qerr, gorm.ErrRecordNotFound) {
		return nil, errs.ErrDB.WithErr(qerr)
	}
	binding.NetworkID = networkID
	vip, err := s.resolveSDWANVirtualIP(ctx, tx, tenantID, nodeID, &binding)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(vip) == "" {
		return nil, nil
	}
	return s.sdwanNodeExpectedCertNetworksWithVIP(ctx, tx, tenantID, networkID, nodeID, net, vip)
}

// sdwanNodeExpectedCertNetworksWithVIP 在已知网络与虚拟 IP 时推导期望网段，
// 避免审批路径重复查询。
func (s *Service) sdwanNodeExpectedCertNetworksWithVIP(ctx context.Context, tx *gorm.DB, tenantID, networkID, nodeID uint64, net *entity.SDWANNetwork, vip string) ([]string, error) {
	if strings.TrimSpace(vip) == "" {
		return nil, nil
	}
	subnetCIDRs, err := s.sdwanNodeCertSubnetCIDRs(ctx, tx, tenantID, networkID, nodeID)
	if err != nil {
		return nil, err
	}
	return sdwanCertNetworks(vip, net.CIDR, subnetCIDRs)
}

// sdwanCertNetworksEqual 判断两组网段集合是否一致（忽略顺序与重复，
// 均在掩码后比较），用于判断已签证书是否需要重签。
func sdwanCertNetworksEqual(a, b []string) bool {
	norm := func(in []string) []string {
		out := make([]string, 0, len(in))
		seen := make(map[string]struct{}, len(in))
		for _, raw := range in {
			p, err := netip.ParsePrefix(strings.TrimSpace(raw))
			if err != nil {
				out = append(out, strings.TrimSpace(raw))
				continue
			}
			s := p.Masked().String()
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
		sort.Strings(out)
		return out
	}
	na, nb := norm(a), norm(b)
	if len(na) != len(nb) {
		return false
	}
	for i := range na {
		if na[i] != nb[i] {
			return false
		}
	}
	return true
}

// parseSDWANCertNetworks 解析证书 PEM 中声明的 vpn.networks。
func parseSDWANCertNetworks(certPEM string) ([]string, error) {
	parsed, _, err := cert.UnmarshalCertificateFromPEM([]byte(certPEM))
	if err != nil {
		return nil, err
	}
	prefixes := parsed.Networks()
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		out = append(out, p.String())
	}
	return out, nil
}

// sdwanNodeCertNeedsReissue 判断已签发的数据面证书是否与期望网段不一致。
// 解析失败（损坏 PEM）同样视为需要重签。
func sdwanNodeCertNeedsReissue(certPEM string, expected []string) bool {
	actual, err := parseSDWANCertNetworks(certPEM)
	if err != nil {
		return true
	}
	return !sdwanCertNetworksEqual(actual, expected)
}

// sdwanReissuedNodeCredential 依据旧证书记录与期望网段重签节点数据面证书。
// 旧记录标记为 renewed，新证书按期望网段签发；调用方事务须同时推进配置版本。
func sdwanReissuedNodeCredential(ctx context.Context, tx *gorm.DB, pkiSvc *pki.Service, tenantID uint64, node *entity.SDWANNode, old *entity.SDWANCert, expected []string, lifetime time.Duration) (*SDWANNodeCredential, error) {
	groups := splitSDWANCertGroups(old.Groups)
	if len(groups) == 0 {
		groups = []string{"node"}
	}
	issued, err := pkiSvc.Reissue(ctx, tx, tenantID, old.Serial, pki.IssueRequest{
		TenantID:     tenantID,
		NetworkID:    old.NetworkID,
		CAID:         old.CAID,
		NodeID:       node.ID,
		Kind:         pki.KindNebula,
		CommonName:   node.SN,
		Organization: old.Org,
		Networks:     expected,
		Groups:       groups,
		Lifetime:     lifetime,
		RenewedFrom:  old.Serial,
		Remark:       "证书网段协商重签",
		CreateBy:     sdwanCertUpdateBy(old),
	})
	if err != nil {
		return nil, err
	}
	cred := &SDWANNodeCredential{
		NetworkID:   old.NetworkID,
		NodeID:      node.ID,
		Kind:        pki.KindNebula,
		Serial:      issued.Cert.Serial,
		Fingerprint: issued.Fingerprint,
		CertPEM:     issued.CertPEM,
		KeyPEM:      issued.KeyPEM,
		CAPEM:       issued.CAPEM,
		NotAfter:    issued.Cert.NotAfter,
	}
	if vip, err := parseSDWANVIPExpectation(expected); err == nil {
		cred.VirtualIP = vip
	}
	return cred, nil
}

// sdwanCertUpdateBy 返回证书记录上的最后修改人，用于重签时的审计字段。
func sdwanCertUpdateBy(rec *entity.SDWANCert) uint64 {
	if rec.UpdateBy != 0 {
		return rec.UpdateBy
	}
	return rec.CreateBy
}

// splitSDWANCertGroups 拆分实体上逗号分隔的分组（与 pki 内部存储格式一致）。
func splitSDWANCertGroups(raw string) []string {
	items := strings.Split(raw, ",")
	out := make([]string, 0, len(items))
	for _, item := range items {
		if v := strings.TrimSpace(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// parseSDWANVIPExpectation 从期望网段中取回节点 VIP（列表首项为 VIP /32）。
func parseSDWANVIPExpectation(expected []string) (string, error) {
	if len(expected) == 0 {
		return "", nil
	}
	p, err := netip.ParsePrefix(expected[0])
	if err != nil {
		return "", err
	}
	if p.Bits() != p.Addr().BitLen() {
		return "", errs.Invalid("期望网段首项不是单一地址")
	}
	return p.Addr().String(), nil
}

// sdwanNodeSubnetCIDRs 过滤出下发给指定节点的子网网段（最小授权）：
// 本节点绑定的子网始终可用；未被任何节点绑定的子网对所有节点可用；
// 已被其它节点独占绑定的子网不下发给本节点。
//
// 入参按 CIDR 升序返回，便于证书指纹稳定（同一数据签出相同序列）。
func sdwanNodeSubnetCIDRs(rows []sdwanSubnetBindingRow, nodeID uint64) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row.BoundNodes) == 0 {
			out = append(out, row.CIDR)
			continue
		}
		for _, bound := range row.BoundNodes {
			if bound == nodeID {
				out = append(out, row.CIDR)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// sdwanSubnetBindingRow 子网及其独占绑定节点集合（解耦数据库以方便单测）。
type sdwanSubnetBindingRow struct {
	CIDR       string
	BoundNodes []uint64
}

// parseSDWANVIP 解析节点虚拟 IP：接受裸地址或带前缀的地址（如 10.88.0.11/16），
// 带前缀时取其地址部分作为节点身份。
func parseSDWANVIP(raw string) (netip.Addr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Addr{}, errs.Invalid("虚拟 IP 不能为空")
	}
	if strings.Contains(raw, "/") {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			return netip.Addr{}, errs.Invalid("虚拟 IP 格式不正确")
		}
		return p.Addr(), nil
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, errs.Invalid("虚拟 IP 格式不正确")
	}
	return addr, nil
}
