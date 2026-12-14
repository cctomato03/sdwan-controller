package entity

import "time"

// ---------------------------------------------------------------------------
// 中继与路径（指标 18/19/20/21/22/33）
// ---------------------------------------------------------------------------

// SDWANRelay 中继节点 sdwan_relay
type SDWANRelay struct {
	Base
	TenantID     uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID       uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	NetworkID    uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	RegionID     uint64     `gorm:"column:region_id;index" json:"regionId,string"`
	PublicAddr   string     `gorm:"column:public_addr;size:255" json:"publicAddr"`
	CapacityMbps int        `gorm:"column:capacity_mbps" json:"capacityMbps"`
	LoadPct      int        `gorm:"column:load_pct" json:"loadPct"`
	Priority     int        `gorm:"column:priority" json:"priority"`
	Status       string     `gorm:"column:status;size:16;index" json:"status"` // up|down|draining
	Advertised   bool       `gorm:"column:advertised" json:"advertised"`
	Forced       bool       `gorm:"column:forced" json:"forced"`
	LastSeen     *time.Time `gorm:"column:last_seen" json:"lastSeen"`
	Options      string     `gorm:"column:options;type:text" json:"options"`
}

func (SDWANRelay) TableName() string { return "sdwan_relay" }

// SDWANPath 节点间路径状态与策略 sdwan_path
type SDWANPath struct {
	Base
	TenantID   uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID     uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	PeerNodeID uint64     `gorm:"column:peer_node_id;index" json:"peerNodeId,string"`
	NetworkID  uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	RelayID    uint64     `gorm:"column:relay_id;index" json:"relayId,string"`
	Mode       string     `gorm:"column:mode;size:16" json:"mode"` // direct|relay|multihop|dynamic
	Hops       string     `gorm:"column:hops;type:text" json:"hops"`
	LatencyMS  int        `gorm:"column:latency_ms" json:"latencyMs"`
	LossPct    float64    `gorm:"column:loss_pct" json:"lossPct"`
	Score      int        `gorm:"column:score" json:"score"`
	Selected   bool       `gorm:"column:selected" json:"selected"`
	Pinned     bool       `gorm:"column:pinned" json:"pinned"`
	Privacy    bool       `gorm:"column:privacy" json:"privacy"` // 隐藏采集节点地址/路径
	UpdatedAt  *time.Time `gorm:"column:path_updated_at" json:"pathUpdatedAt"`
}

func (SDWANPath) TableName() string { return "sdwan_path" }

// SDWANRoute 本地子网发布/路由 sdwan_route（指标 27）
type SDWANRoute struct {
	Base
	TenantID  uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID    uint64 `gorm:"column:node_id;index" json:"nodeId,string"`
	NetworkID uint64 `gorm:"column:network_id;index" json:"networkId,string"`
	SubnetID  uint64 `gorm:"column:subnet_id;index" json:"subnetId,string"`
	CIDR      string `gorm:"column:cidr;size:64" json:"cidr"`
	Kind      string `gorm:"column:kind;size:16" json:"kind"` // local|vpn|inet|blackhole
	Nexthop   string `gorm:"column:nexthop;size:64" json:"nexthop"`
	Metric    int    `gorm:"column:metric" json:"metric"`
	Published bool   `gorm:"column:published" json:"published"`
	Policy    string `gorm:"column:policy;size:16" json:"policy"` // allow|deny
	Status    string `gorm:"column:status;size:16" json:"status"`
}

func (SDWANRoute) TableName() string { return "sdwan_route" }

// ---------------------------------------------------------------------------
// 会话（指标 44/45）
// ---------------------------------------------------------------------------

// SDWANSession 访问会话 sdwan_session
type SDWANSession struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name        string     `gorm:"column:name;size:128" json:"name"`
	UserID      uint64     `gorm:"column:user_id;index" json:"userId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	NetworkID   uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	SubnetID    uint64     `gorm:"column:subnet_id;index" json:"subnetId,string"`
	VirtualIP   string     `gorm:"column:virtual_ip;size:64" json:"virtualIp"`
	SessionKey  string     `gorm:"column:session_key;size:128;uniqueIndex" json:"sessionKey"`
	SurvivalSec int        `gorm:"column:survival_sec" json:"survivalSec"`
	StartedAt   time.Time  `gorm:"column:started_at" json:"startedAt"`
	ExpiresAt   time.Time  `gorm:"column:expires_at;index" json:"expiresAt"`
	RenewedAt   *time.Time `gorm:"column:renewed_at" json:"renewedAt"`
	ReclaimedAt *time.Time `gorm:"column:reclaimed_at" json:"reclaimedAt"`
	Status      string     `gorm:"column:status;size:16;index" json:"status"` // active|expired|reclaimed|revoked
	IsolationOk bool       `gorm:"column:isolation_ok" json:"isolationOk"`
	Config      string     `gorm:"column:config;type:text" json:"config"`
}

func (SDWANSession) TableName() string { return "sdwan_session" }

// ---------------------------------------------------------------------------
// 审计与追踪（指标 5/46）
// ---------------------------------------------------------------------------

// SDWANTrace 消息级全链路追踪记录 sdwan_trace
//
// Hash = SM3(PrevHash || Canonical(record))，Seq 单调递增，形成可校验哈希链。
type SDWANTrace struct {
	BaseLite
	TenantID    uint64    `gorm:"column:tenant_id;uniqueIndex:uk_sdwan_trace_tenant_seq,priority:1" json:"tenantId,string"`
	TraceID     string    `gorm:"column:trace_id;size:64;index" json:"traceId"`
	MsgID       string    `gorm:"column:msg_id;size:64;uniqueIndex" json:"msgId"`
	ParentMsgID string    `gorm:"column:parent_msg_id;size:64;index" json:"parentMsgId"`
	NetworkID   uint64    `gorm:"column:network_id;index" json:"networkId,string"`
	NodeID      uint64    `gorm:"column:node_id;index" json:"nodeId,string"`
	Stage       string    `gorm:"column:stage;size:32;index" json:"stage"`       // enroll|policy|route|session|relay|data
	Decision    string    `gorm:"column:decision;size:16;index" json:"decision"` // allow|deny|forward|drop
	Subject     string    `gorm:"column:subject;size:255" json:"subject"`
	Detail      string    `gorm:"column:detail;type:text" json:"detail"`
	Seq         int64     `gorm:"column:seq;uniqueIndex:uk_sdwan_trace_tenant_seq,priority:2" json:"seq"`
	PrevHash    string    `gorm:"column:prev_hash;size:64" json:"prevHash"`
	Hash        string    `gorm:"column:hash;size:64;index" json:"hash"`
	OccurredAt  time.Time `gorm:"column:occurred_at;index" json:"occurredAt"`
}

func (SDWANTrace) TableName() string { return "sdwan_trace" }

// SDWANConfigDelivery 配置下发与确认 sdwan_config_delivery（指标 2/6/19/26 30s/5s 生效）
type SDWANConfigDelivery struct {
	BaseLite
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	NetworkID   uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	Version     int64      `gorm:"column:version;index" json:"version"`
	Kind        string     `gorm:"column:kind;size:32" json:"kind"` // policy|network|route|relay|link
	Payload     string     `gorm:"column:payload;type:longtext" json:"payload"`
	Signature   string     `gorm:"column:signature;size:255" json:"signature"`
	Status      string     `gorm:"column:status;size:16;index" json:"status"` // pending|delivered|acked|failed
	DeliveredAt *time.Time `gorm:"column:delivered_at" json:"deliveredAt"`
	AckedAt     *time.Time `gorm:"column:acked_at" json:"ackedAt"`
	Error       string     `gorm:"column:error;size:512" json:"error"`
}

func (SDWANConfigDelivery) TableName() string { return "sdwan_config_delivery" }

// SDWANDataRecord 按虚拟网络分区存储的数据 sdwan_data_record（指标 41）
type SDWANDataRecord struct {
	BaseLite
	TenantID   uint64    `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID     uint64    `gorm:"column:node_id;index" json:"nodeId,string"`
	NetworkID  uint64    `gorm:"column:network_id;index" json:"networkId,string"`
	Kind       string    `gorm:"column:kind;size:32;index" json:"kind"`
	Payload    string    `gorm:"column:payload;type:longtext" json:"payload"`
	Hash       string    `gorm:"column:hash;size:64" json:"hash"`
	OccurredAt time.Time `gorm:"column:occurred_at;index" json:"occurredAt"`
}

func (SDWANDataRecord) TableName() string { return "sdwan_data_record" }

// ---------------------------------------------------------------------------
// 流量采集（指标 38/40）
// ---------------------------------------------------------------------------

// SDWANTrafficTask 流量采集任务 sdwan_traffic_task
type SDWANTrafficTask struct {
	Base
	TenantID  uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name      string     `gorm:"column:name;size:128" json:"name"`
	NetworkID uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	NodeID    uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	Type      string     `gorm:"column:type;size:16" json:"type"` // conntrack|netflow|pcap
	Filter    string     `gorm:"column:filter;type:text" json:"filter"`
	Target    string     `gorm:"column:target;size:255" json:"target"`
	Interval  int        `gorm:"column:interval" json:"interval"`
	Status    string     `gorm:"column:status;size:16;index" json:"status"` // running|stopped|error
	LastRunAt *time.Time `gorm:"column:last_run_at" json:"lastRunAt"`
	LastError string     `gorm:"column:last_error;size:512" json:"lastError"`
}

func (SDWANTrafficTask) TableName() string { return "sdwan_traffic_task" }

// SDWANTrafficRecord 流量记录 sdwan_traffic_record
type SDWANTrafficRecord struct {
	BaseLite
	TenantID  uint64    `gorm:"column:tenant_id;index" json:"tenantId,string"`
	TaskID    uint64    `gorm:"column:task_id;index" json:"taskId,string"`
	NetworkID uint64    `gorm:"column:network_id;index" json:"networkId,string"`
	NodeID    uint64    `gorm:"column:node_id;index" json:"nodeId,string"`
	Src       string    `gorm:"column:src;size:64" json:"src"`
	Dst       string    `gorm:"column:dst;size:64" json:"dst"`
	Protocol  string    `gorm:"column:protocol;size:16" json:"protocol"`
	SrcPort   int       `gorm:"column:src_port" json:"srcPort"`
	DstPort   int       `gorm:"column:dst_port" json:"dstPort"`
	Bytes     int64     `gorm:"column:bytes" json:"bytes"`
	Packets   int64     `gorm:"column:packets" json:"packets"`
	App       string    `gorm:"column:app;size:64" json:"app"`
	StartedAt time.Time `gorm:"column:started_at" json:"startedAt"`
	EndedAt   time.Time `gorm:"column:ended_at" json:"endedAt"`
}

func (SDWANTrafficRecord) TableName() string { return "sdwan_traffic_record" }

// ---------------------------------------------------------------------------
// 实例业务迁移与接管（指标 48）
// ---------------------------------------------------------------------------

// SDWANMigration 实例业务主备迁移 sdwan_migration
type SDWANMigration struct {
	Base
	TenantID   uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NetworkID  uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	NodeID     uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	FromNodeID uint64     `gorm:"column:from_node_id;index" json:"fromNodeId,string"`
	ToNodeID   uint64     `gorm:"column:to_node_id;index" json:"toNodeId,string"`
	Mode       string     `gorm:"column:mode;size:16" json:"mode"`           // failover|manual|switchback
	Status     string     `gorm:"column:status;size:16;index" json:"status"` // pending|running|verifying|done|failed|rolledback
	Step       string     `gorm:"column:step;size:64" json:"step"`
	Verify     string     `gorm:"column:verify;type:text" json:"verify"`
	StartedAt  *time.Time `gorm:"column:started_at" json:"startedAt"`
	FinishedAt *time.Time `gorm:"column:finished_at" json:"finishedAt"`
	Error      string     `gorm:"column:error;size:512" json:"error"`
}

func (SDWANMigration) TableName() string { return "sdwan_migration" }

// SDWANHALease 控制器高可用租约 sdwan_ha_lease（指标 35）
type SDWANHALease struct {
	BaseLite
	// RegionID 唯一：每个区域只允许一条租约记录，并发抢占依赖唯一索引兜底。
	// 租约记录只就地更新、永不软删除，因此不会与软删除语义冲突。
	RegionID  uint64    `gorm:"column:region_id;uniqueIndex:uk_sdwan_ha_lease_region" json:"regionId,string"`
	Holder    string    `gorm:"column:holder;size:128" json:"holder"`
	Token     string    `gorm:"column:token;size:128" json:"token"`
	ExpiresAt time.Time `gorm:"column:expires_at;index" json:"expiresAt"`
	RenewedAt time.Time `gorm:"column:renewed_at" json:"renewedAt"`
	Status    string    `gorm:"column:status;size:16" json:"status"`
}

func (SDWANHALease) TableName() string { return "sdwan_ha_lease" }
