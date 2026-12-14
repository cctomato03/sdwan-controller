// Package protocol 是控制面（sdwan-controller）与数据面（sdwan-agent）之间
// 的唯一契约层：双方交互的 wire 类型、错误码与协议版本全部定义在此。
//
// 拆分仓库后两侧各自持有本包的副本（module 路径分别为
// sdwan-controller/internal/protocol 与 sdwan-agent/internal/protocol），
// 字段名、JSON 标签与语义必须逐字节一致；任何一侧修改都属于协议变更，
// 必须同步另一侧并在 CHANGELOG 中记录 ProtocolVersion 递增。
//
// 约定（与原 internal/agent/dto.go、internal/service 保持一致）：
//   - uint64 一律使用 json:",string" 标签，避免 JS/JSON 精度问题；
//   - 令牌/私钥类敏感字段明文只在响应中出现一次，请求中不回显。
package protocol

import "time"

// ProtocolVersion 协议版本。破坏性变更（字段删除/语义变化）时递增；
// Agent 心跳上报 agentVersion，控制面可据此判断兼容性。
const ProtocolVersion = 1

// ---------------------------------------------------------------------------
// 零接触入网（ZTP）：/api/v1/public/sdwan/enroll*
// ---------------------------------------------------------------------------

// EnrollSubmitReq 入网提交参数（ZTP 上电注册）。
//
// 控制器对同一「令牌 + SN」幂等：重复提交返回已有申请，不重复消耗令牌次数。
type EnrollSubmitReq struct {
	Token      string `json:"token" binding:"required"`
	SN         string `json:"sn" binding:"required,max=128"`
	DeviceID   string `json:"deviceId" binding:"max=64"`
	Hostname   string `json:"hostname" binding:"max=128"`
	Arch       string `json:"arch" binding:"max=32"`
	OS         string `json:"os" binding:"max=64"`
	DeviceType string `json:"deviceType" binding:"max=32"`
	PublicIP   string `json:"publicIp" binding:"max=64"`
	Timestamp  int64  `json:"timestamp"`
	Nonce      string `json:"nonce" binding:"max=128"`
	Signature  string `json:"signature" binding:"max=128"`
}

// EnrollStatusReq 公开入网状态查询参数。
type EnrollStatusReq struct {
	Token string `json:"token" binding:"required"`
	SN    string `json:"sn" binding:"required,max=128"`
	// 签名三字段（可选）：require_enroll_signature 开启时必填。
	Timestamp int64  `json:"timestamp"`
	Nonce     string `json:"nonce" binding:"max=128"`
	Signature string `json:"signature" binding:"max=128"`
}

// EnrollStatusResult 公开入网状态（只暴露领取与阶段，不含证书材料）。
type EnrollStatusResult struct {
	NodeID     uint64     `json:"nodeId,string"`
	SN         string     `json:"sn"`
	Stage      string     `json:"stage"`
	Claimed    bool       `json:"claimed"`
	ClaimedAt  *time.Time `json:"claimedAt"`
	NodeStatus string     `json:"nodeStatus"`
	Ready      bool       `json:"ready"`
	Message    string     `json:"message"`
}

// EnrollClaimReq 一次性领取凭据参数。
type EnrollClaimReq struct {
	Token    string `json:"token" binding:"required"`
	SN       string `json:"sn" binding:"required,max=128"`
	DeviceID string `json:"deviceId,omitempty" binding:"max=64"`
	// 签名三字段（可选）：require_enroll_signature 开启时必填。
	Timestamp int64  `json:"timestamp"`
	Nonce     string `json:"nonce" binding:"max=128"`
	Signature string `json:"signature" binding:"max=128"`
}

// NodeCredential 节点证书材料；私钥只允许写入磁盘，禁止打印。
type NodeCredential struct {
	NetworkID   uint64     `json:"networkId,string"`
	NodeID      uint64     `json:"nodeId,string"`
	Kind        string     `json:"kind"`
	Serial      string     `json:"serial"`
	Fingerprint string     `json:"fingerprint"`
	CertPEM     string     `json:"certPem"`
	KeyPEM      string     `json:"keyPem"`
	CAPEM       string     `json:"caPem"`
	VirtualIP   string     `json:"virtualIp,omitempty"`
	NotAfter    *time.Time `json:"notAfter"`
}

// EnrollClaimResult 领取结果：长期令牌与证书材料均只返回一次。
type EnrollClaimResult struct {
	TenantID     uint64           `json:"tenantId,string"`
	NodeID       uint64           `json:"nodeId,string"`
	SN           string           `json:"sn"`
	Stage        string           `json:"stage"`
	AgentToken   string           `json:"agentToken"`
	TokenExpires *time.Time       `json:"tokenExpiresAt"`
	Credentials  []NodeCredential `json:"credentials"`
	Mgmt         *NodeCredential  `json:"mgmt"`
	// MgmtURL 管理通道地址（启用 mTLS 时为 https://host:8443）。
	MgmtURL string `json:"mgmtUrl,omitempty"`
	// ControllerCA 校验控制器服务端证书的 CA（启用 mTLS 时下发，Agent 只存本机）。
	ControllerCA string `json:"controllerCa,omitempty"`
	// DeviceID 设备唯一标识（不可变）。
	DeviceID string `json:"deviceId,omitempty"`
	// Authorization 设备在库存台账中的授权/项目信息。
	Authorization *AgentAuthorization `json:"authorization,omitempty"`
}

// AgentAuthorization Agent 本地 Web 展示的授权/项目信息（来自控制面库存台账）。
type AgentAuthorization struct {
	Registered    bool   `json:"registered"`
	Required      bool   `json:"required"`
	DeviceID      string `json:"deviceId"`
	Status        string `json:"status"`
	ModelCode     string `json:"modelCode"`
	ModelName     string `json:"modelName"`
	Project       string `json:"project"`
	Customer      string `json:"customer"`
	Warehouse     string `json:"warehouse"`
	WarrantyUntil string `json:"warrantyUntil,omitempty"`
}

// ---------------------------------------------------------------------------
// 心跳：POST /api/v1/agent/heartbeat
// ---------------------------------------------------------------------------

// HeartbeatReq Agent 心跳上报参数。
type HeartbeatReq struct {
	DeviceID      string `json:"deviceId" binding:"max=64"`
	AgentVersion  string `json:"agentVersion" binding:"max=32"`
	NebulaVersion string `json:"nebulaVersion" binding:"max=32"`
	Health        *int   `json:"health"`
	PublicIP      string `json:"publicIp" binding:"max=64"`
}

// HeartbeatNetwork 节点在单个虚拟网络上的配置版本。
type HeartbeatNetwork struct {
	NetworkID     uint64 `json:"networkId,string"`
	ConfigVersion int64  `json:"configVersion"`
	VirtualIP     string `json:"virtualIp"`
	Role          string `json:"role"`
}

// HeartbeatResult 心跳结果：节点状态与各网络最新配置版本，供 Agent 决定是否拉取。
type HeartbeatResult struct {
	NodeID        uint64              `json:"nodeId,string"`
	NodeStatus    string              `json:"nodeStatus"`
	DeviceID      string              `json:"deviceId,omitempty"`
	Authorization *AgentAuthorization `json:"authorization,omitempty"`
	Networks      []HeartbeatNetwork  `json:"networks"`
	ServerTime    time.Time           `json:"serverTime"`
}

// ---------------------------------------------------------------------------
// 配置下发：POST /api/v1/agent/config 与 /config/ack
// ---------------------------------------------------------------------------

// AgentConfigReq Agent 拉取自身节点配置的入参。
type AgentConfigReq struct {
	NetworkID uint64 `json:"networkId,string"`
	RootDir   string `json:"rootDir"`
}

// AgentConfigResult Agent 配置拉取结果（payload 在 unchanged 时也返回，便于重启恢复）。
type AgentConfigResult struct {
	NodeID      uint64    `json:"nodeId,string"`
	NetworkID   uint64    `json:"networkId,string"`
	DeliveryID  uint64    `json:"deliveryId,string"`
	Version     int64     `json:"version"`
	Fingerprint string    `json:"fingerprint"`
	Payload     string    `json:"payload"`
	Unchanged   bool      `json:"unchanged"`
	Status      string    `json:"status"`
	ServerTime  time.Time `json:"serverTime"`
}

// ConfigAckReq 节点回执下发结果。
type ConfigAckReq struct {
	DeliveryID uint64 `json:"deliveryId,string"`
	Version    int64  `json:"version"`
	Success    bool   `json:"success"`
	Error      string `json:"error"`
}

// ---------------------------------------------------------------------------
// 凭据刷新：POST /api/v1/agent/credentials/refresh
// ---------------------------------------------------------------------------

// CredentialResult 证书刷新结果：只包含当前已签发证书材料。
type CredentialResult struct {
	TenantID    uint64           `json:"tenantId,string"`
	NodeID      uint64           `json:"nodeId,string"`
	SN          string           `json:"sn"`
	Status      string           `json:"status"`
	Credentials []NodeCredential `json:"credentials"`
	Mgmt        *NodeCredential  `json:"mgmt"`
	ServerTime  time.Time        `json:"serverTime"`
}

// ---------------------------------------------------------------------------
// 会话生命周期：POST /api/v1/agent/sessions 与 /sessions/renew
// ---------------------------------------------------------------------------

// SessionCreateReq 节点创建会话参数。
type SessionCreateReq struct {
	NetworkID   uint64 `json:"networkId,string"`
	SubnetID    uint64 `json:"subnetId,string"`
	UserID      uint64 `json:"userId,string"`
	Name        string `json:"name"`
	TTLSeconds  int    `json:"ttlSeconds"`
	SurvivalSec int    `json:"survivalSec"`
	Config      string `json:"config"`
}

// SessionRenewReq 节点续期参数。
type SessionRenewReq struct {
	SessionKey string `json:"sessionKey"`
	TTLSeconds int    `json:"ttlSeconds"`
}

// ---------------------------------------------------------------------------
// 数据记录上报：POST /api/v1/agent/data-records[/batch]
// ---------------------------------------------------------------------------

// DataRecordAppendReq 节点上报数据记录参数。
type DataRecordAppendReq struct {
	NetworkID  uint64    `json:"networkId,string"`
	Kind       string    `json:"kind"`
	Payload    string    `json:"payload"`
	OccurredAt time.Time `json:"occurredAt"`
}

// DataRecordBatchReq 批量上报参数。
type DataRecordBatchReq struct {
	Records []DataRecordAppendReq `json:"records"`
}

// DataRecordBatchItem 批量上报返回的单条写入结果（仅回传标识与哈希，
// 不回显载荷，避免响应体与请求体等量膨胀）。
type DataRecordBatchItem struct {
	ID   uint64 `json:"id,string"`
	Hash string `json:"hash"`
}

// DataRecordBatchResp 批量上报结果。
type DataRecordBatchResp struct {
	Count   int                   `json:"count"`
	Records []DataRecordBatchItem `json:"records"`
}
