// Package nebula 负责把 SDWAN 控制面的配置编译成 Nebula 节点配置，
// 并在节点上运行/守护“一个虚拟网络一个实例”的核验进程。
//
// 设计要点（对应技术指标 13/14/15）：
//   - 每个虚拟网络在节点上对应一个独立的 Nebula 实例、独立 tun 设备、
//     独立目录与独立的 CA/证书/私钥，单个实例崩溃不影响其它实例。
//   - 实例的配置文件由控制面下发，渲染必须是确定性的（同样的输入产生
//     逐字节相同的输出），这样才能用指纹判断“配置是否变化”。
package nebula

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ConfigSpec 是 Nebula 节点配置的强类型模型。
//
// 字段与 Nebula 1.11 的配置键一一对应；未实现的键不在此模型中，
// 渲染时也不会出现，避免把控制面不理解的东西透传给数据面。
type ConfigSpec struct {
	PKI            PKI                 `yaml:"pki"`
	StaticHostMap  map[string][]string `yaml:"static_host_map,omitempty"`
	Lighthouse     Lighthouse          `yaml:"lighthouse"`
	Listen         Listen              `yaml:"listen"`
	Routines       int                 `yaml:"routines,omitempty"`
	Punchy         *Punchy             `yaml:"punchy,omitempty"`
	Cipher         string              `yaml:"cipher,omitempty"`
	PreferredRange []string            `yaml:"preferred_ranges,omitempty"`
	Relay          *Relay              `yaml:"relay,omitempty"`
	Tun            Tun                 `yaml:"tun"`
	Firewall       *Firewall           `yaml:"firewall,omitempty"`
	Logging        Logging             `yaml:"logging"`
	Stats          *Stats              `yaml:"stats,omitempty"`
	Handshakes     *Handshakes         `yaml:"handshakes,omitempty"`
	Tunnels        *Tunnels            `yaml:"tunnels,omitempty"`
}

// PKI 描述实例使用的 CA/证书/私钥路径。
type PKI struct {
	CA                string   `yaml:"ca"`
	Cert              string   `yaml:"cert"`
	Key               string   `yaml:"key"`
	Blocklist         []string `yaml:"blocklist,omitempty"`
	DisconnectInvalid *bool    `yaml:"disconnect_invalid,omitempty"`
}

// Lighthouse 描述灯塔角色与发现配置。
type Lighthouse struct {
	AmLighthouse   bool            `yaml:"am_lighthouse"`
	Interval       int             `yaml:"interval,omitempty"`
	Hosts          []string        `yaml:"hosts,omitempty"`
	AdvertiseAddrs []string        `yaml:"advertise_addrs,omitempty"`
	LocalAllowList map[string]any  `yaml:"local_allow_list,omitempty"`
	RemoteAllow    map[string]bool `yaml:"remote_allow_list,omitempty"`
	ServeDNS       bool            `yaml:"serve_dns,omitempty"`
	DNS            *DNS            `yaml:"dns,omitempty"`
}

// DNS 描述灯塔内置 DNS。
type DNS struct {
	Host string `yaml:"host,omitempty"`
	Port int    `yaml:"port,omitempty"`
}

// Listen 描述 UDP 监听参数。
type Listen struct {
	Host        string `yaml:"host"`
	Port        int    `yaml:"port"`
	Batch       int    `yaml:"batch,omitempty"`
	ReadBuffer  int    `yaml:"read_buffer,omitempty"`
	WriteBuffer int    `yaml:"write_buffer,omitempty"`
	SoMark      int    `yaml:"so_mark,omitempty"`
}

// Punchy 描述 UDP 穿透行为。
type Punchy struct {
	Punch   bool `yaml:"punch"`
	Respond bool `yaml:"respond"`
}

// Relay 描述中继角色与中继列表。
type Relay struct {
	Relays    []string `yaml:"relays,omitempty"`
	AmRelay   bool     `yaml:"am_relay"`
	UseRelays *bool    `yaml:"use_relays,omitempty"`
}

// Tun 描述 tun 设备与路由。
type Tun struct {
	Disabled           bool          `yaml:"disabled"`
	Dev                string        `yaml:"dev"`
	MTU                int           `yaml:"mtu,omitempty"`
	TXQueue            int           `yaml:"tx_queue,omitempty"`
	DropLocalBroadcast bool          `yaml:"drop_local_broadcast"`
	DropMulticast      bool          `yaml:"drop_multicast"`
	Routes             []TunRoute    `yaml:"routes,omitempty"`
	UnsafeRoutes       []UnsafeRoute `yaml:"unsafe_routes,omitempty"`
}

// TunRoute 是写入 tun 设备的路由，必须落在本实例的虚拟网段内。
type TunRoute struct {
	Route string `yaml:"route"`
	MTU   int    `yaml:"mtu"`
}

// UnsafeRoute 是通过对端网关转发的路由，支持加权多路径（指标 21）。
type UnsafeRoute struct {
	Route   string    `yaml:"route"`
	Via     []Gateway `yaml:"via,omitempty"`
	MTU     int       `yaml:"mtu,omitempty"`
	Metric  int       `yaml:"metric,omitempty"`
	Install *bool     `yaml:"install,omitempty"`
}

// Gateway 是 unsafe_route 的一个下一跳。
type Gateway struct {
	Gateway string `yaml:"gateway"`
	Weight  int    `yaml:"weight,omitempty"`
}

// Firewall 是 Nebula 内置防火墙（默认拒绝）。控制面的 ACL 编译结果最终
// 展开为这里的 inbound 规则，实现“源/目的地址+端口”的强制访问控制（指标 26）。
type Firewall struct {
	InboundAction  string         `yaml:"inbound_action,omitempty"`
	OutboundAction string         `yaml:"outbound_action,omitempty"`
	Conntrack      *Conntrack     `yaml:"conntrack,omitempty"`
	Inbound        []FirewallRule `yaml:"inbound,omitempty"`
	Outbound       []FirewallRule `yaml:"outbound,omitempty"`
}

// Conntrack 描述连接跟踪超时。
type Conntrack struct {
	TCPTimeout     string `yaml:"tcp_timeout,omitempty"`
	UDPTimeout     string `yaml:"udp_timeout,omitempty"`
	DefaultTimeout string `yaml:"default_timeout,omitempty"`
}

// FirewallRule 对应 Nebula 的一条入站/出站规则。选择器只能取其一。
type FirewallRule struct {
	Port      string   `yaml:"port"`
	Proto     string   `yaml:"proto,omitempty"`
	Host      string   `yaml:"host,omitempty"`
	Group     string   `yaml:"group,omitempty"`
	Groups    []string `yaml:"groups,omitempty"`
	CIDR      string   `yaml:"cidr,omitempty"`
	LocalCIDR string   `yaml:"local_cidr,omitempty"`
	CAName    string   `yaml:"ca_name,omitempty"`
	CASha     string   `yaml:"ca_sha,omitempty"`
}

// Logging 描述日志输出。
type Logging struct {
	Level            string `yaml:"level"`
	Format           string `yaml:"format,omitempty"`
	DisableTimestamp bool   `yaml:"disable_timestamp,omitempty"`
}

// Stats 描述指标上报。
type Stats struct {
	Type      string `yaml:"type"`
	Listen    string `yaml:"listen,omitempty"`
	Path      string `yaml:"path,omitempty"`
	Interval  string `yaml:"interval,omitempty"`
	Prefix    string `yaml:"prefix,omitempty"`
	Namespace string `yaml:"namespace,omitempty"`
	Subsystem string `yaml:"subsystem,omitempty"`
	Protocol  string `yaml:"protocol,omitempty"`
	Host      string `yaml:"host,omitempty"`
}

// Handshakes 描述握手重试参数（影响“隧道建立 <50ms”的收敛速度，指标 23）。
type Handshakes struct {
	TryInterval string `yaml:"try_interval,omitempty"`
}

// Tunnels 描述隧道的空闲回收（指标 44：会话生命周期可控）。
type Tunnels struct {
	DropInactive      *bool  `yaml:"drop_inactive,omitempty"`
	InactivityTimeout string `yaml:"inactivity_timeout,omitempty"`
}

// header 是渲染产物首行，用于人工识别“此文件由控制面生成，不要手改”。
const header = "# Code generated by sdwan nebula renderer. DO NOT EDIT.\n"

// Render 渲染为 YAML。输入相同则输出逐字节相同：
// struct 字段顺序固定，map 由 yaml.v3 按键排序，渲染不包含时间戳。
func (c *ConfigSpec) Render() ([]byte, error) {
	body, err := yaml.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("渲染 nebula 配置: %w", err)
	}
	out := make([]byte, 0, len(header)+len(body))
	out = append(out, header...)
	out = append(out, body...)
	return out, nil
}

var (
	tunDevPattern  = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
	firewallProtos = map[string]struct{}{"": {}, "any": {}, "tcp": {}, "udp": {}, "icmp": {}}
)

// Validate 只校验与配置自身语义相关的约束（证书路径是否存在由调用方保证）。
func (c *ConfigSpec) Validate() error {
	return c.validate(false, nil)
}

// ValidateWith 在 Validate 基础上额外校验路由与虚拟网段的包含关系：
// tun.routes 必须落在某个网段内，tun.unsafe_routes 必须不在任何网段内。
// networks 为 nil 时跳过该组检查。
func (c *ConfigSpec) ValidateWith(networks []netip.Prefix) error {
	return c.validate(true, networks)
}

func (c *ConfigSpec) validate(checkPKI bool, networks []netip.Prefix) error {
	if checkPKI {
		if strings.TrimSpace(c.PKI.CA) == "" || strings.TrimSpace(c.PKI.Cert) == "" || strings.TrimSpace(c.PKI.Key) == "" {
			return fmt.Errorf("pki.ca / pki.cert / pki.key 不能为空")
		}
	}
	if err := c.Lighthouse.validate(); err != nil {
		return err
	}
	if c.Listen.Port < 0 || c.Listen.Port > 65535 {
		return fmt.Errorf("listen.port 非法: %d", c.Listen.Port)
	}
	if c.Relay != nil {
		if c.Relay.AmRelay && len(c.Relay.Relays) > 0 {
			return fmt.Errorf("relay.am_relay 为 true 时不能再配置 relay.relays")
		}
		for _, r := range c.Relay.Relays {
			if _, err := netip.ParseAddr(strings.TrimSpace(r)); err != nil {
				return fmt.Errorf("relay.relays 需为中继的 Nebula IP，非法 %q", r)
			}
		}
	}
	for _, r := range c.PreferredRange {
		if _, err := netip.ParsePrefix(strings.TrimSpace(r)); err != nil {
			return fmt.Errorf("preferred_ranges 非法 %q: %w", r, err)
		}
	}
	if err := c.Tun.validate(networks); err != nil {
		return err
	}
	if c.Firewall != nil {
		if err := c.Firewall.validate(); err != nil {
			return err
		}
	}
	if strings.TrimSpace(c.Logging.Level) == "" {
		return fmt.Errorf("logging.level 不能为空")
	}
	if c.Stats != nil {
		switch strings.ToLower(strings.TrimSpace(c.Stats.Type)) {
		case "prometheus", "graphite":
		default:
			return fmt.Errorf("stats.type 非法: %q（仅支持 prometheus/graphite）", c.Stats.Type)
		}
	}
	// static_host_map 的键必须是对端 Nebula IP，值为 host:port。
	for ip, addrs := range c.StaticHostMap {
		if _, err := netip.ParseAddr(strings.TrimSpace(ip)); err != nil {
			return fmt.Errorf("static_host_map 键必须为 Nebula IP，非法 %q", ip)
		}
		for _, a := range addrs {
			if _, _, err := net.SplitHostPort(strings.TrimSpace(a)); err != nil {
				return fmt.Errorf("static_host_map[%s] 需为 host:port，非法 %q", ip, a)
			}
		}
	}
	return nil
}

func (l *Lighthouse) validate() error {
	if !l.AmLighthouse && len(l.Hosts) == 0 {
		return fmt.Errorf("非灯塔节点必须配置 lighthouse.hosts")
	}
	for _, h := range l.Hosts {
		if _, err := netip.ParseAddr(strings.TrimSpace(h)); err != nil {
			return fmt.Errorf("lighthouse.hosts 需为 Nebula IP，非法 %q", h)
		}
	}
	for _, a := range l.AdvertiseAddrs {
		if _, _, err := net.SplitHostPort(strings.TrimSpace(a)); err != nil {
			return fmt.Errorf("lighthouse.advertise_addrs 需为 host:port，非法 %q", a)
		}
	}
	return nil
}

func (t *Tun) validate(networks []netip.Prefix) error {
	if dev := strings.TrimSpace(t.Dev); dev != "" {
		if !tunDevPattern.MatchString(dev) {
			return fmt.Errorf("tun.dev 非法 %q（仅允许字母数字与 _.-）", dev)
		}
		if len(dev) > 15 {
			return fmt.Errorf("tun.dev 超长 %q（Linux 接口名上限 15 字节）", dev)
		}
	}
	if t.MTU != 0 && t.MTU < 500 {
		return fmt.Errorf("tun.mtu 不得小于 500（当前 %d）", t.MTU)
	}
	for i, r := range t.Routes {
		p, err := netip.ParsePrefix(strings.TrimSpace(r.Route))
		if err != nil {
			return fmt.Errorf("tun.routes[%d].route 非法 %q: %w", i, r.Route, err)
		}
		if r.MTU < 500 {
			return fmt.Errorf("tun.routes[%d].mtu 不得小于 500（当前 %d）", i, r.MTU)
		}
		if networks != nil && !containedInAny(p, networks) {
			return fmt.Errorf("tun.routes[%d] %s 不在本实例的虚拟网段内", i, p)
		}
	}
	for i, r := range t.UnsafeRoutes {
		p, err := netip.ParsePrefix(strings.TrimSpace(r.Route))
		if err != nil {
			return fmt.Errorf("tun.unsafe_routes[%d].route 非法 %q: %w", i, r.Route, err)
		}
		if networks != nil && containedInAny(p, networks) {
			return fmt.Errorf("tun.unsafe_routes[%d] %s 落在虚拟网段内，应使用 tun.routes", i, p)
		}
		if len(r.Via) == 0 {
			return fmt.Errorf("tun.unsafe_routes[%d] 缺少 via", i)
		}
		for j, g := range r.Via {
			if _, err := netip.ParseAddr(strings.TrimSpace(g.Gateway)); err != nil {
				return fmt.Errorf("tun.unsafe_routes[%d].via[%d] 需为 Nebula IP，非法 %q", i, j, g.Gateway)
			}
			if g.Weight < 0 {
				return fmt.Errorf("tun.unsafe_routes[%d].via[%d].weight 不能为负", i, j)
			}
		}
		if r.MTU != 0 && r.MTU < 500 {
			return fmt.Errorf("tun.unsafe_routes[%d].mtu 不得小于 500（当前 %d）", i, r.MTU)
		}
		if r.Metric < 0 {
			return fmt.Errorf("tun.unsafe_routes[%d].metric 不能为负", i)
		}
	}
	return nil
}

func (f *Firewall) validate() error {
	switch strings.ToLower(strings.TrimSpace(f.InboundAction)) {
	case "", "drop", "reject":
	default:
		return fmt.Errorf("firewall.inbound_action 非法 %q（仅支持 drop/reject）", f.InboundAction)
	}
	switch strings.ToLower(strings.TrimSpace(f.OutboundAction)) {
	case "", "drop", "reject":
	default:
		return fmt.Errorf("firewall.outbound_action 非法 %q（仅支持 drop/reject）", f.OutboundAction)
	}
	for i, r := range f.Inbound {
		if err := r.validate("firewall.inbound", i); err != nil {
			return err
		}
	}
	for i, r := range f.Outbound {
		if err := r.validate("firewall.outbound", i); err != nil {
			return err
		}
	}
	return nil
}

func (r *FirewallRule) validate(section string, i int) error {
	proto := strings.ToLower(strings.TrimSpace(r.Proto))
	if _, ok := firewallProtos[proto]; !ok {
		return fmt.Errorf("%s[%d].proto 非法 %q", section, i, r.Proto)
	}
	if err := validateFirewallPort(r.Port, proto); err != nil {
		return fmt.Errorf("%s[%d]: %w", section, i, err)
	}
	if r.Group != "" && len(r.Groups) > 0 {
		return fmt.Errorf("%s[%d]: group 与 groups 不能同时设置", section, i)
	}
	if strings.TrimSpace(r.Host) == "" && strings.TrimSpace(r.Group) == "" && len(r.Groups) == 0 &&
		strings.TrimSpace(r.CIDR) == "" && strings.TrimSpace(r.LocalCIDR) == "" &&
		strings.TrimSpace(r.CAName) == "" && strings.TrimSpace(r.CASha) == "" {
		return fmt.Errorf("%s[%d]: 至少需要一个选择器（host/group/groups/cidr/local_cidr/ca_name/ca_sha）", section, i)
	}
	for _, key := range []string{"cidr", "local_cidr"} {
		v := strings.TrimSpace(r.CIDR)
		if key == "local_cidr" {
			v = strings.TrimSpace(r.LocalCIDR)
		}
		if v == "" || v == "any" {
			continue
		}
		if _, err := netip.ParsePrefix(v); err != nil {
			return fmt.Errorf("%s[%d].%s 非法 %q: %w", section, i, key, v, err)
		}
	}
	return nil
}

// validateFirewallPort 校验 Nebula 的端口语法：any / fragment / 单端口 / lo-hi。
// ICMP 规则不接受具体端口，否则规则永远不命中。
func validateFirewallPort(port, proto string) error {
	v := strings.ToLower(strings.TrimSpace(port))
	if v == "" {
		return fmt.Errorf("port 不能为空")
	}
	if v == "any" || v == "fragment" {
		return nil
	}
	lo, hi := v, v
	if strings.Contains(v, "-") {
		parts := strings.SplitN(v, "-", 2)
		lo, hi = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	loNum, err := strconv.ParseUint(lo, 10, 16)
	if err != nil {
		return fmt.Errorf("port 非法 %q", port)
	}
	hiNum, err := strconv.ParseUint(hi, 10, 16)
	if err != nil || loNum > hiNum {
		return fmt.Errorf("port 范围非法 %q", port)
	}
	if proto == "icmp" {
		return fmt.Errorf("proto=icmp 的规则不能指定端口 %q", port)
	}
	return nil
}

func containedInAny(p netip.Prefix, networks []netip.Prefix) bool {
	for _, n := range networks {
		if n.Contains(p.Addr()) && p.Bits() >= n.Bits() {
			return true
		}
	}
	return false
}
