package entity

import "time"

// ---------------------------------------------------------------------------
// 身份与 PKI：CA、证书、入网令牌（指标 4/8/9/10/11/12/41）
// ---------------------------------------------------------------------------

// SDWANCA 虚拟网络独立 CA sdwan_ca
type SDWANCA struct {
	Base
	TenantID  uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NetworkID uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	Name      string     `gorm:"column:name;size:128" json:"name"`
	Kind      string     `gorm:"column:kind;size:16;index" json:"kind"` // ecdsa|sm2
	Subject   string     `gorm:"column:subject;size:255" json:"subject"`
	CertPEM   string     `gorm:"column:cert_pem;type:longtext" json:"-"`
	KeyEnc    string     `gorm:"column:key_enc;type:longtext" json:"-"`
	Serial    string     `gorm:"column:serial;size:128" json:"serial"`
	NotBefore *time.Time `gorm:"column:not_before" json:"notBefore"`
	NotAfter  *time.Time `gorm:"column:not_after" json:"notAfter"`
	Status    string     `gorm:"column:status;size:16;index" json:"status"` // active|retired
	IsRoot    bool       `gorm:"column:is_root" json:"isRoot"`
	// ActiveKey 仅 active CA 有值（tenant:network:kind），唯一索引保证跨实例串行；
	// 退场/轮换时须同时置 NULL。json 不导出，避免泄露内部约束键。
	ActiveKey *string `gorm:"column:active_key;uniqueIndex:uk_sdwan_ca_active_key" json:"-"`
}

func (SDWANCA) TableName() string { return "sdwan_ca" }

// SDWANCert 节点证书全生命周期记录 sdwan_cert（指标 8/9/10/11）
type SDWANCert struct {
	Base
	TenantID     uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NetworkID    uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	CAID         uint64     `gorm:"column:ca_id;index" json:"caId,string"`
	NodeID       uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	Serial       string     `gorm:"column:serial;size:128;uniqueIndex" json:"serial"`
	Subject      string     `gorm:"column:subject;size:255" json:"subject"`
	Kind         string     `gorm:"column:kind;size:16" json:"kind"` // nebula|mgmt|sm2
	Fingerprint  string     `gorm:"column:fingerprint;size:128;index" json:"fingerprint"`
	CertPEM      string     `gorm:"column:cert_pem;type:longtext" json:"certPem"`
	KeyEnc       string     `gorm:"column:key_enc;type:longtext" json:"-"` // AES-256-GCM 加密后的私钥（PEM）
	Org          string     `gorm:"column:org;size:128" json:"org"`
	Networks     string     `gorm:"column:networks;type:text" json:"networks"`
	Groups       string     `gorm:"column:cert_groups;type:text" json:"groups"`
	Permissions  string     `gorm:"column:permissions;type:text" json:"permissions"`
	NotBefore    *time.Time `gorm:"column:not_before" json:"notBefore"`
	NotAfter     *time.Time `gorm:"column:not_after;index" json:"notAfter"`
	Status       string     `gorm:"column:status;size:16;index" json:"status"` // issued|revoked|expired|renewed
	RevokeReason string     `gorm:"column:revoke_reason;size:255" json:"revokeReason"`
	RevokedAt    *time.Time `gorm:"column:revoked_at" json:"revokedAt"`
	RenewedFrom  string     `gorm:"column:renewed_from;size:128" json:"renewedFrom"`
}

func (SDWANCert) TableName() string { return "sdwan_cert" }

// SDWANEnrollmentToken 零接触入网令牌 sdwan_enrollment_token（指标 3/4/43）
type SDWANEnrollmentToken struct {
	Base
	TenantID   uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name       string     `gorm:"column:name;size:128" json:"name"`
	TokenHash  string     `gorm:"column:token_hash;size:128;uniqueIndex" json:"-"`
	TokenHint  string     `gorm:"column:token_hint;size:32" json:"tokenHint"`
	NodeHint   string     `gorm:"column:node_hint;size:128" json:"nodeHint"`
	NetworkIDs string     `gorm:"column:network_ids;type:text" json:"networkIds"`
	Role       string     `gorm:"column:role;size:32" json:"role"`
	MaxUses    int        `gorm:"column:max_uses" json:"maxUses"`
	UsedCount  int        `gorm:"column:used_count" json:"usedCount"`
	ExpiresAt  *time.Time `gorm:"column:expires_at;index" json:"expiresAt"`
	Status     string     `gorm:"column:status;size:16;index" json:"status"` // active|expired|revoked|exhausted
}

func (SDWANEnrollmentToken) TableName() string { return "sdwan_enrollment_token" }

// SDWANEnrollment ZTP 入网记录（含安全等待检查点） sdwan_enrollment（指标 3/43）
type SDWANEnrollment struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	TokenID     uint64     `gorm:"column:token_id;index" json:"tokenId,string"`
	SN          string     `gorm:"column:sn;size:128;index" json:"sn"`
	DeviceID    string     `gorm:"column:device_id;size:64;index" json:"deviceId"`
	Stage       string     `gorm:"column:stage;size:32;index" json:"stage"` // requested|verified|certified|ready|failed|waiting
	Checkpoint  string     `gorm:"column:checkpoint;type:text" json:"checkpoint"`
	ClientIP    string     `gorm:"column:client_ip;size:64" json:"clientIp"`
	AgentArch   string     `gorm:"column:agent_arch;size:32" json:"agentArch"`
	LastError   string     `gorm:"column:last_error;size:512" json:"lastError"`
	CompletedAt *time.Time `gorm:"column:completed_at" json:"completedAt"`
	// ClaimedAt / ClaimedIP 记录一次性凭据领取（防重复领取、可审计）；stage 保持 ready。
	ClaimedAt *time.Time `gorm:"column:claimed_at" json:"claimedAt"`
	ClaimedIP string     `gorm:"column:claimed_ip;size:64" json:"claimedIp"`
}

func (SDWANEnrollment) TableName() string { return "sdwan_enrollment" }

// SDWANNodeToken Agent 长期访问令牌 sdwan_node_token。
//
// 审批领取后签发，用于 Agent 调用控制面（不同于 ZTP 入网令牌）。
// 数据库只保存 SHA-256 哈希与前后各 4 位提示，明文仅在签发响应中出现一次。
type SDWANNodeToken struct {
	Base
	TenantID   uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID     uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	Name       string     `gorm:"column:name;size:128" json:"name"`
	TokenHash  string     `gorm:"column:token_hash;size:128;uniqueIndex" json:"-"`
	TokenHint  string     `gorm:"column:token_hint;size:32" json:"tokenHint"`
	Status     string     `gorm:"column:status;size:16;index" json:"status"` // active|revoked
	ExpiresAt  *time.Time `gorm:"column:expires_at;index" json:"expiresAt"`
	LastUsedAt *time.Time `gorm:"column:last_used_at" json:"lastUsedAt"`
	RevokedAt  *time.Time `gorm:"column:revoked_at" json:"revokedAt"`
}

func (SDWANNodeToken) TableName() string { return "sdwan_node_token" }

// SDWANNodeIdentity 节点身份凭证（管理通道 mTLS/SM2） sdwan_node_identity
type SDWANNodeIdentity struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	Kind        string     `gorm:"column:kind;size:16" json:"kind"` // ecdsa|sm2
	Subject     string     `gorm:"column:subject;size:255" json:"subject"`
	Serial      string     `gorm:"column:serial;size:128;index" json:"serial"`
	Fingerprint string     `gorm:"column:fingerprint;size:128;index" json:"fingerprint"`
	CertPEM     string     `gorm:"column:cert_pem;type:longtext" json:"certPem"`
	Status      string     `gorm:"column:status;size:16;index" json:"status"` // active|revoked
	NotAfter    *time.Time `gorm:"column:not_after" json:"notAfter"`
}

func (SDWANNodeIdentity) TableName() string { return "sdwan_node_identity" }

// ---------------------------------------------------------------------------
// 策略与安全域（指标 19/24/25/26/28/29/30/31/47）
// ---------------------------------------------------------------------------

// SDWANSecurityDomain 安全域 sdwan_security_domain
type SDWANSecurityDomain struct {
	Base
	TenantID      uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name          string `gorm:"column:name;size:128" json:"name"`
	Code          string `gorm:"column:code;size:64;uniqueIndex" json:"code"`
	DefaultAction string `gorm:"column:default_action;size:8" json:"defaultAction"` // allow|deny
	Priority      int    `gorm:"column:priority" json:"priority"`
	ZeroTrust     bool   `gorm:"column:zero_trust" json:"zeroTrust"`
	Description   string `gorm:"column:description;size:512" json:"description"`
}

func (SDWANSecurityDomain) TableName() string { return "sdwan_security_domain" }

// SDWANPolicy 统一策略表 sdwan_policy
//
// Kind: acl（源/目的地址+端口）| domain（安全域）| abac（属性）| relay（中继路径）
//
//	| route（路由）| nat（出口映射）
//
// Subject 为 ABAC 条件 JSON（角色/标签/位置/时间等）。
type SDWANPolicy struct {
	Base
	TenantID   uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name       string     `gorm:"column:name;size:128" json:"name"`
	Kind       string     `gorm:"column:kind;size:16;index" json:"kind"`
	SrcDomain  uint64     `gorm:"column:src_domain;index" json:"srcDomain,string"`
	DstDomain  uint64     `gorm:"column:dst_domain;index" json:"dstDomain,string"`
	SrcCIDR    string     `gorm:"column:src_cidr;size:255" json:"srcCidr"`
	DstCIDR    string     `gorm:"column:dst_cidr;size:255" json:"dstCidr"`
	Protocol   string     `gorm:"column:protocol;size:16" json:"protocol"` // tcp|udp|icmp|any
	Ports      string     `gorm:"column:ports;size:128" json:"ports"`      // 80,443,8000-9000
	Action     string     `gorm:"column:action;size:16" json:"action"`     // allow|deny|relay|reject
	Priority   int        `gorm:"column:priority;index" json:"priority"`
	Subject    string     `gorm:"column:subject;type:text" json:"subject"`
	NetworkIDs string     `gorm:"column:network_ids;type:text" json:"networkIds"`
	Enabled    bool       `gorm:"column:enabled;index" json:"enabled"`
	ValidFrom  *time.Time `gorm:"column:valid_from" json:"validFrom"`
	ValidTo    *time.Time `gorm:"column:valid_to;index" json:"validTo"`
	Version    int64      `gorm:"column:version;index" json:"version"`
	Source     string     `gorm:"column:source;size:32" json:"source"` // manual|abac|escape|temp
}

func (SDWANPolicy) TableName() string { return "sdwan_policy" }

// SDWANTempGrant 临时授权 sdwan_temp_grant（指标 24/31/47）
type SDWANTempGrant struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name        string     `gorm:"column:name;size:128" json:"name"`
	PolicyID    uint64     `gorm:"column:policy_id;index" json:"policyId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	SrcCIDR     string     `gorm:"column:src_cidr;size:255" json:"srcCidr"`
	DstCIDR     string     `gorm:"column:dst_cidr;size:255" json:"dstCidr"`
	Protocol    string     `gorm:"column:protocol;size:16" json:"protocol"`
	Ports       string     `gorm:"column:ports;size:128" json:"ports"`
	Reason      string     `gorm:"column:reason;size:512" json:"reason"`
	ApprovedBy  uint64     `gorm:"column:approved_by" json:"approvedBy,string"`
	ValidFrom   time.Time  `gorm:"column:valid_from" json:"validFrom"`
	ValidTo     time.Time  `gorm:"column:valid_to;index" json:"validTo"`
	Status      string     `gorm:"column:status;size:16;index" json:"status"` // active|expired|revoked
	ReclaimedAt *time.Time `gorm:"column:reclaimed_at" json:"reclaimedAt"`
	Scope       string     `gorm:"column:scope;size:16" json:"scope"` // policy|escape|session
}

func (SDWANTempGrant) TableName() string { return "sdwan_temp_grant" }

// SDWANEscapeGrant 逃生模式授权 sdwan_escape_grant（指标 47）
type SDWANEscapeGrant struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	Reason      string     `gorm:"column:reason;size:512" json:"reason"`
	Scope       string     `gorm:"column:scope;type:text" json:"scope"`
	ValidFrom   time.Time  `gorm:"column:valid_from" json:"validFrom"`
	ValidTo     time.Time  `gorm:"column:valid_to;index" json:"validTo"`
	Status      string     `gorm:"column:status;size:16;index" json:"status"` // active|expired|revoked
	ReclaimedAt *time.Time `gorm:"column:reclaimed_at" json:"reclaimedAt"`
	ApprovedBy  uint64     `gorm:"column:approved_by" json:"approvedBy,string"`
}

func (SDWANEscapeGrant) TableName() string { return "sdwan_escape_grant" }
