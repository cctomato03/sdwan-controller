package pki

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/netip"
	"sort"
	"strings"
	"time"
)

// 证书种类（sdwan_cert.kind）。
const (
	// KindNebula Nebula 数据面证书（ECDSA P-256），每个虚拟网络独立 CA 签发。
	KindNebula = "nebula"
	// KindMgmt 管理通道证书（标准 X.509，ECDSA P-256，mTLS）。
	KindMgmt = "mgmt"
	// KindSM2 管理通道国密证书（SM2/SM3，gmsm X.509）。
	KindSM2 = "sm2"
)

// CA 种类（sdwan_ca.kind）。
const (
	CAKindECDSA = "ecdsa"
	CAKindSM2   = "sm2"
)

const (
	// DefaultCALifetime CA 默认有效期（10 年）。
	DefaultCALifetime = 10 * 365 * 24 * time.Hour
	// DefaultLeafLifetime 终端证书默认有效期（1 年）。
	DefaultLeafLifetime = 365 * 24 * time.Hour
	// clockSkew 签发时向前放宽的时间，容忍节点与控制面的时钟偏差。
	clockSkew = 5 * time.Minute
	// maxNameLength Nebula 证书名称上限（与 cert.MaxNameLength 保持一致）。
	maxNameLength = 253
)

// generateP256Key 生成 Nebula 使用的 P-256 密钥对。
//
// 返回原始标量（32 字节）与未压缩公钥（65 字节，0x04 开头）。
func generateP256Key() (privRaw, pubRaw []byte, err error) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("生成 P-256 密钥失败: %w", err)
	}
	return key.Bytes(), key.PublicKey().Bytes(), nil
}

// randomSerial 生成 128 位随机序列号（32 位十六进制小写字符串）。
func randomSerial() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成证书序列号失败: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// hostPrefixes 把 CIDR / 裸 IP 列表规范化为去重、排序后的前缀集合。
//
// Nebula 证书的 Networks 字段要求有序且不能重复，这里统一处理；
// 裸地址按主机前缀（/32、/128）处理。CIDR 一律归一到网络地址（掩码形式）。
func hostPrefixes(networks, ips []string) ([]netip.Prefix, error) {
	return hostPrefixesKeepHost(networks, ips, false)
}

// hostPrefixesKeepHost 同 hostPrefixes，但 keepHostAddr 为真时 CIDR 保留写入时的
// 主机地址，即 10.88.0.2/16 不会被归一为 10.88.0.0/16。
//
// 数据面证书必须使用该变体：Nebula 的 myVpnAddrsTable 会把证书中每个网络的
// Addr() 按 /32 插入（pki.go），若所有节点的证书都写同一个网络地址（如
// 10.88.0.0/16），各节点表内都含 10.88.0.0/32，握手时对端网络命中自身表，
// 被判定 “Refusing to handshake with myself” 而无法建链。保留主机地址后，
// 每个节点的 Addr() 是自身 VIP，互不相交；掩码范围仍覆盖整个网络，
// tun.routes 的包含校验（overlay/route.go 按掩码范围比较）不受影响。
func hostPrefixesKeepHost(networks, ips []string, keepHostAddr bool) ([]netip.Prefix, error) {
	seen := make(map[string]struct{}, len(networks)+len(ips))
	out := make([]netip.Prefix, 0, len(networks)+len(ips))
	add := func(raw string) error {
		s := strings.TrimSpace(raw)
		if s == "" {
			return nil
		}
		var p netip.Prefix
		if strings.Contains(s, "/") {
			parsed, err := netip.ParsePrefix(s)
			if err != nil {
				return fmt.Errorf("非法地址段 %q: %w", s, err)
			}
			if keepHostAddr {
				p = netip.PrefixFrom(parsed.Addr(), parsed.Bits())
			} else {
				p = parsed.Masked()
			}
		} else {
			addr, err := netip.ParseAddr(s)
			if err != nil {
				return fmt.Errorf("非法地址 %q: %w", s, err)
			}
			addr = addr.Unmap()
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		if p.Addr().Zone() != "" {
			return fmt.Errorf("地址不允许携带 zone: %q", s)
		}
		key := p.String()
		if _, ok := seen[key]; ok {
			return nil
		}
		seen[key] = struct{}{}
		out = append(out, p)
		return nil
	}
	for _, s := range networks {
		if err := add(s); err != nil {
			return nil, err
		}
	}
	for _, s := range ips {
		if err := add(s); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}

// splitList 拆分逗号分隔列表，忽略空白项。
func splitList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// prefixStrings 把前缀集合转换为字符串列表。
func prefixStrings(prefixes []netip.Prefix) []string {
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		out = append(out, p.String())
	}
	return out
}

// derefTime 安全解引用时间指针。
func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// serialNumber 把十六进制序列号转换为 x509 所需的 big.Int。
//
// 序列号必须为正数（RFC 5280）；空串或非法十六进制直接报错，
// 避免签发出一张无法解析的证书。
func serialNumber(serial string) (*big.Int, error) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(serial), "0x"))
	if s == "" {
		return nil, fmt.Errorf("证书序列号不能为空")
	}
	n, ok := new(big.Int).SetString(s, 16)
	if !ok {
		return nil, fmt.Errorf("非法证书序列号 %q", serial)
	}
	if n.Sign() <= 0 {
		return nil, fmt.Errorf("证书序列号必须为正数: %q", serial)
	}
	return n, nil
}

// fingerprintDER 计算 DER 编码证书的 SHA-256 指纹（小写十六进制）。
//
// 与 Nebula 证书的 Fingerprint() 对齐，便于统一在 sdwan_cert.fingerprint 中检索。
func fingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// normalizeGroups 去空白、去重并保持首次出现顺序。
//
// Nebula v2 证书对 Groups 不做排序/校验，这里只做规范化，避免同一分组因
// 空白或重复导致防火墙策略匹配不一致。
func normalizeGroups(groups []string) []string {
	seen := make(map[string]struct{}, len(groups))
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		if _, ok := seen[g]; ok {
			continue
		}
		seen[g] = struct{}{}
		out = append(out, g)
	}
	return out
}
