// Package policy 实现 SDWAN 统一策略引擎：安全域、ACL、ABAC 与临时授权。
//
// 引擎以「不可变快照 + 原子替换」的方式提供在线决策：
//   - 控制面写入策略后调用 Reload（或启动 Start 周期刷新，默认 2s）发布新快照；
//   - 数据面每次都读取 atomic 快照，不持有锁，保证指标 26 的“5 秒内生效”；
//   - 每个租户独立编译、独立查找，跨租户请求在进入规则匹配前即被拒绝（指标 37）；
//   - 规则编译失败时该租户整体 fail-closed，避免错误策略被静默忽略。
//
// 规则匹配顺序：
//  1. 逃生授权（指标 47）——节点级绕过，优先于一切规则；
//  2. 临时授权（指标 24/31）——带有效期，过期立即失效；
//  3. 普通策略——按 Priority 升序；同优先级内 deny/reject 优先（deny-wins）；
//  4. 未命中时按安全域默认动作 → 网络默认动作 → 同网络默认放行 逐级回退。
//
// 所有策略/授权均以 TenantID 分区，租户之间不存在任何可见性。
package policy

import (
	"net/netip"
	"time"
)

// 策略类型。只有 acl/domain/abac（以及空值，视为 acl）参与访问决策；
// relay/route/nat 由路径与出口子系统使用，不会进入访问决策。
const (
	KindACL    = "acl"
	KindDomain = "domain"
	KindABAC   = "abac"
	KindRelay  = "relay"
	KindRoute  = "route"
	KindNAT    = "nat"
)

// 决策动作。
const (
	ActionAllow  = "allow"
	ActionDeny   = "deny"
	ActionReject = "reject" // 拒绝并回送拒绝报文（TCP RST / ICMP unreachable）
	ActionRelay  = "relay"  // 允许，但必须经中继转发（指标 19/33）
)

// 默认动作。
const (
	DefaultAllow = "allow"
	DefaultDeny  = "deny"
)

// 临时授权作用域。
const (
	ScopePolicy  = "policy"
	ScopeEscape  = "escape"
	ScopeSession = "session"
)

const (
	// DefaultRefreshInterval 快照刷新周期，需保证策略变更 5 秒内生效（指标 26）。
	DefaultRefreshInterval = 2 * time.Second
	// MinGrantValidity 临时授权最短有效期（指标 31：有效期不小于 1 分钟）。
	MinGrantValidity = time.Minute
	// MaxEscapeValidity 逃生授权最长有效期，避免逃生模式无限期敞开。
	MaxEscapeValidity = 24 * time.Hour
)

// Subject 是发起决策时携带的主体属性，用于 ABAC/CBAC 判定。
type Subject struct {
	NodeID   uint64            `json:"nodeId,string"`
	TenantID uint64            `json:"tenantId,string"`
	Roles    []string          `json:"roles"`    // 角色（CBAC）
	Tags     map[string]string `json:"tags"`     // 标签，全部匹配（AND）
	Location string            `json:"location"` // 位置/站点
	Now      time.Time         `json:"-"`        // 已废弃：决策时间由引擎时钟决定，此字段不再生效
}

// Request 是一次访问决策请求。地址/端口为空表示未知，按“不匹配具体条件”处理。
type Request struct {
	TenantID    uint64     `json:"tenantId,string"`
	NetworkID   uint64     `json:"networkId,string"`
	SrcNodeID   uint64     `json:"srcNodeId,string"`
	DstNodeID   uint64     `json:"dstNodeId,string"`
	SrcIP       netip.Addr `json:"-"`
	DstIP       netip.Addr `json:"-"`
	Protocol    string     `json:"protocol"`
	SrcPort     uint16     `json:"srcPort"`
	DstPort     uint16     `json:"dstPort"`
	SrcDomainID uint64     `json:"srcDomainId,string"`
	DstDomainID uint64     `json:"dstDomainId,string"`
	Subject     *Subject   `json:"subject,omitempty"`
}

// Decision 是策略决策结果。
type Decision struct {
	Allow       bool   `json:"allow"`
	Action      string `json:"action"`
	PolicyID    uint64 `json:"policyId,string"`
	GrantID     uint64 `json:"grantId,string"`
	RuleName    string `json:"ruleName,omitempty"`
	Reason      string `json:"reason,omitempty"`
	CrossTenant bool   `json:"crossTenant,omitempty"` // 跨租户访问尝试（应记录审计）
}

func allow(reason string) Decision {
	return Decision{Allow: true, Action: ActionAllow, Reason: reason}
}

func deny(reason string) Decision {
	return Decision{Allow: false, Action: ActionDeny, Reason: reason}
}
