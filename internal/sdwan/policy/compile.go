package policy

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// portRange 为闭区间端口范围。
type portRange struct {
	lo uint16
	hi uint16
}

// compiledPolicy 是编译后的策略规则，匹配过程零分配、无反射。
type compiledPolicy struct {
	id         uint64
	name       string
	kind       string
	priority   int
	action     string
	networkIDs []uint64
	srcDomain  uint64
	dstDomain  uint64
	src        []netip.Prefix
	dst        []netip.Prefix
	anySrc     bool
	anyDst     bool
	protocol   string
	ports      []portRange
	subject    *subjectCond
	validFrom  *time.Time
	validTo    *time.Time
}

// compiledGrant 是编译后的临时/逃生授权。授权总是 allow。
type compiledGrant struct {
	id       uint64
	name     string
	policyID uint64
	nodeID   uint64
	src      []netip.Prefix
	dst      []netip.Prefix
	protocol string
	ports    []portRange
	from     time.Time
	to       time.Time
	scope    string
	escape   bool
}

// subjectCond 是 ABAC/CBAC 主体条件。所有类别之间为 AND，类别内部按语义（角色/位置为 OR，标签为 AND）。
type subjectCond struct {
	roles     map[string]struct{}
	tags      map[string]string
	locations map[string]struct{}
	weekdays  map[int]struct{}
	timeFrom  int
	timeTo    int
	hasWindow bool
}

type subjectSpec struct {
	Roles     []string          `json:"roles"`
	Role      string            `json:"role"`
	Tags      map[string]string `json:"tags"`
	Locations []string          `json:"locations"`
	Location  string            `json:"location"`
	Weekdays  []int             `json:"weekdays"`
	TimeFrom  string            `json:"timeFrom"`
	TimeTo    string            `json:"timeTo"`
}

type domainState struct {
	code      string
	action    string
	zeroTrust bool
	priority  int
}

type networkState struct {
	code     string
	disabled bool
	action   string
}

type tenantState struct {
	id       uint64
	rules    []*compiledPolicy
	domains  map[uint64]*domainState
	networks map[uint64]*networkState
	grants   []*compiledGrant
	escapes  []*compiledGrant
	broken   []string
}

type snapshot struct {
	version     int64
	loadedAt    time.Time
	fingerprint string
	tenants     map[uint64]*tenantState
	warnings    []string
}

func accessKind(kind string) bool {
	switch normalizeKind(kind) {
	case KindACL, KindDomain, KindABAC:
		return true
	default:
		return false
	}
}

func normalizeKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return KindACL
	}
	return k
}

func normalizeAction(action string) string {
	return strings.ToLower(strings.TrimSpace(action))
}

// normalizeProto 归一化协议名，兼容数字协议号。
func normalizeProto(proto string) string {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "", "any", "*", "all":
		return ""
	case "6", "tcp":
		return "tcp"
	case "17", "udp":
		return "udp"
	case "1", "icmp":
		return "icmp"
	default:
		return strings.ToLower(strings.TrimSpace(proto))
	}
}

func normalizeToken(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// parsePrefixList 解析逗号分隔的 CIDR/裸地址列表；空值或 any 表示不限制。
func parsePrefixList(text string) ([]netip.Prefix, error) {
	text = strings.TrimSpace(text)
	if text == "" || text == "*" || strings.EqualFold(text, "any") {
		return nil, nil
	}
	parts := strings.Split(text, ",")
	out := make([]netip.Prefix, 0, len(parts))
	for _, raw := range parts {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if strings.EqualFold(item, "any") || item == "*" {
			return nil, nil
		}
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("CIDR 非法 %q: %w", item, err)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("IP 地址非法 %q: %w", item, err)
		}
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// parsePortList 解析 "80,443,8000-9000"。
func parsePortList(text string) ([]portRange, error) {
	text = strings.TrimSpace(text)
	if text == "" || text == "*" || strings.EqualFold(text, "any") {
		return nil, nil
	}
	fields := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' })
	out := make([]portRange, 0, len(fields))
	for _, f := range fields {
		if f == "" {
			continue
		}
		if strings.EqualFold(f, "any") || f == "*" {
			return nil, nil
		}
		if strings.Contains(f, "-") {
			pair := strings.SplitN(f, "-", 2)
			lo, err1 := parsePort(pair[0])
			hi, err2 := parsePort(pair[1])
			if err1 != nil || err2 != nil || lo > hi {
				return nil, fmt.Errorf("端口范围非法 %q", f)
			}
			out = append(out, portRange{lo: lo, hi: hi})
			continue
		}
		p, err := parsePort(f)
		if err != nil {
			return nil, err
		}
		out = append(out, portRange{lo: p, hi: p})
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func parsePort(s string) (uint16, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 16)
	if err != nil {
		return 0, fmt.Errorf("端口非法 %q", s)
	}
	return uint16(n), nil
}

func parseIDList(text string) ([]uint64, error) {
	text = strings.TrimSpace(text)
	if text == "" || text == "*" || strings.EqualFold(text, "any") {
		return nil, nil
	}
	fields := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' })
	out := make([]uint64, 0, len(fields))
	for _, f := range fields {
		if f == "" {
			continue
		}
		v, err := strconv.ParseUint(strings.TrimSpace(f), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("ID 列表非法 %q", f)
		}
		if v == 0 {
			return nil, nil // 0 表示不限制
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func parseSubject(text string) (*subjectCond, error) {
	text = strings.TrimSpace(text)
	if text == "" || text == "{}" {
		return nil, nil
	}
	var spec subjectSpec
	dec := json.NewDecoder(strings.NewReader(text))
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("ABAC 条件 JSON 非法: %w", err)
	}
	c := &subjectCond{}
	if len(spec.Roles) > 0 {
		c.roles = make(map[string]struct{}, len(spec.Roles))
		for _, r := range spec.Roles {
			if v := normalizeToken(r); v != "" {
				c.roles[v] = struct{}{}
			}
		}
	}
	if c.roles == nil && strings.TrimSpace(spec.Role) != "" {
		c.roles = map[string]struct{}{normalizeToken(spec.Role): {}}
	}
	if len(spec.Tags) > 0 {
		c.tags = make(map[string]string, len(spec.Tags))
		for k, v := range spec.Tags {
			key := strings.TrimSpace(k)
			if key != "" {
				c.tags[key] = strings.TrimSpace(v)
			}
		}
	}
	if len(spec.Locations) > 0 || strings.TrimSpace(spec.Location) != "" {
		c.locations = make(map[string]struct{})
		for _, l := range spec.Locations {
			if v := normalizeToken(l); v != "" {
				c.locations[v] = struct{}{}
			}
		}
		if v := normalizeToken(spec.Location); v != "" {
			c.locations[v] = struct{}{}
		}
	}
	if len(spec.Weekdays) > 0 {
		c.weekdays = make(map[int]struct{}, len(spec.Weekdays))
		for _, d := range spec.Weekdays {
			if d >= 1 && d <= 7 {
				c.weekdays[d] = struct{}{}
			}
		}
	}
	if strings.TrimSpace(spec.TimeFrom) != "" || strings.TrimSpace(spec.TimeTo) != "" {
		from, err := parseClock(spec.TimeFrom)
		if err != nil {
			return nil, err
		}
		to, err := parseClock(spec.TimeTo)
		if err != nil {
			return nil, err
		}
		c.timeFrom, c.timeTo, c.hasWindow = from, to, true
	}
	if len(c.roles) == 0 && len(c.tags) == 0 && len(c.locations) == 0 && len(c.weekdays) == 0 && !c.hasWindow {
		return nil, nil
	}
	return c, nil
}

const endOfDay = 24*60 - 1

func parseClock(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("时间窗缺少起止时间")
	}
	parts := strings.SplitN(s, ":", 2)
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 24 {
		return 0, fmt.Errorf("时间非法 %q", s)
	}
	m := 0
	if len(parts) == 2 {
		m, err = strconv.Atoi(parts[1])
		if err != nil || m < 0 || m > 59 {
			return 0, fmt.Errorf("时间非法 %q", s)
		}
	}
	total := h*60 + m
	if total > endOfDay {
		total = endOfDay
	}
	return total, nil
}

func compilePolicy(p entity.SDWANPolicy, now time.Time) (*compiledPolicy, error) {
	c := &compiledPolicy{
		id:       p.ID,
		name:     p.Name,
		kind:     normalizeKind(p.Kind),
		priority: p.Priority,
		action:   normalizeAction(p.Action),
	}
	if c.name == "" {
		c.name = "policy-" + strconv.FormatUint(p.ID, 10)
	}
	switch c.action {
	case ActionAllow, ActionDeny, ActionReject, ActionRelay:
	default:
		return nil, fmt.Errorf("策略 %d 动作非法: %q", p.ID, p.Action)
	}
	if p.ValidFrom != nil && p.ValidTo != nil && !p.ValidTo.After(*p.ValidFrom) {
		return nil, fmt.Errorf("策略 %d 有效期非法", p.ID)
	}
	c.validFrom = p.ValidFrom
	c.validTo = p.ValidTo
	c.srcDomain = p.SrcDomain
	c.dstDomain = p.DstDomain

	proto := normalizeProto(p.Protocol)
	switch proto {
	case "", "tcp", "udp", "icmp":
	default:
		return nil, fmt.Errorf("策略 %d 协议非法: %q", p.ID, p.Protocol)
	}
	c.protocol = proto

	var err error
	if c.src, err = parsePrefixList(p.SrcCIDR); err != nil {
		return nil, fmt.Errorf("策略 %d 源地址: %w", p.ID, err)
	}
	if c.dst, err = parsePrefixList(p.DstCIDR); err != nil {
		return nil, fmt.Errorf("策略 %d 目的地址: %w", p.ID, err)
	}
	c.anySrc, c.anyDst = len(c.src) == 0, len(c.dst) == 0

	if proto != "icmp" {
		if c.ports, err = parsePortList(p.Ports); err != nil {
			return nil, fmt.Errorf("策略 %d 端口: %w", p.ID, err)
		}
	}
	if c.networkIDs, err = parseIDList(p.NetworkIDs); err != nil {
		return nil, fmt.Errorf("策略 %d 网络列表: %w", p.ID, err)
	}
	if c.subject, err = parseSubject(p.Subject); err != nil {
		return nil, fmt.Errorf("策略 %d: %w", p.ID, err)
	}
	return c, nil
}

func compileGrant(g entity.SDWANTempGrant, escape bool) (*compiledGrant, error) {
	// 逃生授权是节点级绕过：NodeID 为 0 时 match 不会做节点限制，
	// 会退化成租户级 allow-all，必须拒绝编译（指标 47）。
	if escape && g.NodeID == 0 {
		return nil, fmt.Errorf("授权 %d: 逃生授权必须绑定节点", g.ID)
	}
	if !g.ValidTo.After(g.ValidFrom) {
		return nil, fmt.Errorf("授权 %d 有效期非法", g.ID)
	}
	src, err := parsePrefixList(g.SrcCIDR)
	if err != nil {
		return nil, fmt.Errorf("授权 %d 源地址: %w", g.ID, err)
	}
	dst, err := parsePrefixList(g.DstCIDR)
	if err != nil {
		return nil, fmt.Errorf("授权 %d 目的地址: %w", g.ID, err)
	}
	proto := normalizeProto(g.Protocol)
	ports, err := parsePortList(g.Ports)
	if err != nil {
		return nil, fmt.Errorf("授权 %d 端口: %w", g.ID, err)
	}
	return &compiledGrant{
		id:       g.ID,
		name:     g.Name,
		policyID: g.PolicyID,
		nodeID:   g.NodeID,
		src:      src,
		dst:      dst,
		protocol: proto,
		ports:    ports,
		from:     g.ValidFrom,
		to:       g.ValidTo,
		scope:    g.Scope,
		escape:   escape,
	}, nil
}

func buildSnapshot(now time.Time, policies []entity.SDWANPolicy, domains []entity.SDWANSecurityDomain,
	networks []entity.SDWANNetwork, grants []entity.SDWANTempGrant, escapes []entity.SDWANEscapeGrant) *snapshot {
	s := &snapshot{loadedAt: now, tenants: make(map[uint64]*tenantState)}
	get := func(tenantID uint64) *tenantState {
		ts := s.tenants[tenantID]
		if ts == nil {
			ts = &tenantState{
				id:       tenantID,
				domains:  make(map[uint64]*domainState),
				networks: make(map[uint64]*networkState),
			}
			s.tenants[tenantID] = ts
		}
		return ts
	}

	for _, d := range domains {
		get(d.TenantID).domains[d.ID] = &domainState{
			code:      strings.TrimSpace(d.Code),
			action:    normalizeAction(d.DefaultAction),
			zeroTrust: d.ZeroTrust,
			priority:  d.Priority,
		}
	}
	for _, n := range networks {
		get(n.TenantID).networks[n.ID] = &networkState{
			code:     strings.TrimSpace(n.Code),
			disabled: n.Status == 0,
			action:   normalizeAction(n.DefaultAction),
		}
	}
	for _, p := range policies {
		if !accessKind(p.Kind) {
			continue
		}
		ts := get(p.TenantID)
		c, err := compilePolicy(p, now)
		if err != nil {
			ts.broken = append(ts.broken, err.Error())
			s.warnings = append(s.warnings, err.Error())
			continue
		}
		ts.rules = append(ts.rules, c)
	}
	for _, g := range grants {
		ts := get(g.TenantID)
		if g.Status != "" && g.Status != "active" {
			continue
		}
		c, err := compileGrant(g, false)
		if err != nil {
			ts.broken = append(ts.broken, err.Error())
			s.warnings = append(s.warnings, err.Error())
			continue
		}
		ts.grants = append(ts.grants, c)
	}
	for _, g := range escapes {
		ts := get(g.TenantID)
		if g.Status != "" && g.Status != "active" {
			continue
		}
		c, err := compileGrant(entity.SDWANTempGrant{
			Base:      g.Base,
			TenantID:  g.TenantID,
			NodeID:    g.NodeID,
			ValidFrom: g.ValidFrom,
			ValidTo:   g.ValidTo,
			Scope:     ScopeEscape,
		}, true)
		if err != nil {
			ts.broken = append(ts.broken, err.Error())
			s.warnings = append(s.warnings, err.Error())
			continue
		}
		ts.escapes = append(ts.escapes, c)
	}

	for _, ts := range s.tenants {
		sort.SliceStable(ts.rules, func(i, j int) bool {
			if ts.rules[i].priority != ts.rules[j].priority {
				return ts.rules[i].priority < ts.rules[j].priority
			}
			return ts.rules[i].id < ts.rules[j].id
		})
		sort.SliceStable(ts.grants, func(i, j int) bool {
			if !ts.grants[i].from.Equal(ts.grants[j].from) {
				return ts.grants[i].from.Before(ts.grants[j].from)
			}
			return ts.grants[i].id < ts.grants[j].id
		})
		sort.SliceStable(ts.escapes, func(i, j int) bool { return ts.escapes[i].id < ts.escapes[j].id })
	}
	return s
}

// match 判断请求是否命中该规则。now 为决策时间。
func (p *compiledPolicy) match(req *Request, now time.Time) bool {
	if p.validFrom != nil && now.Before(*p.validFrom) {
		return false
	}
	if p.validTo != nil && !now.Before(*p.validTo) {
		return false
	}
	if len(p.networkIDs) > 0 && !containsID(p.networkIDs, req.NetworkID) {
		return false
	}
	if p.srcDomain != 0 && p.srcDomain != req.SrcDomainID {
		return false
	}
	if p.dstDomain != 0 && p.dstDomain != req.DstDomainID {
		return false
	}
	if p.protocol != "" && p.protocol != req.Protocol {
		return false
	}
	if len(p.ports) > 0 && !matchPort(p.ports, req.DstPort) {
		return false
	}
	if !p.anySrc && (!req.SrcIP.IsValid() || !matchPrefixes(p.src, req.SrcIP)) {
		return false
	}
	if !p.anyDst && (!req.DstIP.IsValid() || !matchPrefixes(p.dst, req.DstIP)) {
		return false
	}
	if p.subject != nil && !p.subject.match(req, now) {
		return false
	}
	return true
}

func (g *compiledGrant) match(req *Request, now time.Time) bool {
	if now.Before(g.from) || !now.Before(g.to) {
		return false
	}
	if g.nodeID != 0 && req.SrcNodeID != g.nodeID && req.DstNodeID != g.nodeID {
		return false
	}
	if g.protocol != "" && g.protocol != req.Protocol {
		return false
	}
	if len(g.ports) > 0 && !matchPort(g.ports, req.DstPort) {
		return false
	}
	if len(g.src) > 0 && (!req.SrcIP.IsValid() || !matchPrefixes(g.src, req.SrcIP)) {
		return false
	}
	if len(g.dst) > 0 && (!req.DstIP.IsValid() || !matchPrefixes(g.dst, req.DstIP)) {
		return false
	}
	return true
}

func (c *subjectCond) match(req *Request, now time.Time) bool {
	s := req.Subject
	if s == nil {
		return false
	}
	if len(c.roles) > 0 {
		hit := false
		for _, r := range s.Roles {
			if _, ok := c.roles[normalizeToken(r)]; ok {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	if len(c.tags) > 0 {
		for k, want := range c.tags {
			if got, ok := lookupTag(s.Tags, k); !ok || strings.TrimSpace(got) != want {
				return false
			}
		}
	}
	if len(c.locations) > 0 {
		if _, ok := c.locations[normalizeToken(s.Location)]; !ok {
			return false
		}
	}
	if len(c.weekdays) > 0 {
		wd := int(now.Weekday())
		if wd == 0 {
			wd = 7
		}
		if _, ok := c.weekdays[wd]; !ok {
			return false
		}
	}
	if c.hasWindow {
		minute := now.Hour()*60 + now.Minute()
		if c.timeFrom <= c.timeTo {
			if minute < c.timeFrom || minute > c.timeTo {
				return false
			}
		} else if minute < c.timeFrom && minute > c.timeTo {
			return false
		}
	}
	return true
}

func lookupTag(tags map[string]string, key string) (string, bool) {
	if tags == nil {
		return "", false
	}
	if v, ok := tags[key]; ok {
		return v, true
	}
	// 允许大小写不敏感匹配，便于前端录入。
	for k, v := range tags {
		if strings.EqualFold(strings.TrimSpace(k), key) {
			return v, true
		}
	}
	return "", false
}

func matchPrefixes(prefixes []netip.Prefix, addr netip.Addr) bool {
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func matchPort(ports []portRange, port uint16) bool {
	if port == 0 {
		return false
	}
	for _, r := range ports {
		if port >= r.lo && port <= r.hi {
			return true
		}
	}
	return false
}

func containsID(ids []uint64, id uint64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}
