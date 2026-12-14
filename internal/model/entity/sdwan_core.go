package entity

import "time"

// ---------------------------------------------------------------------------
// SDWAN 核心实体：虚拟网络、子网、IPAM、节点与节点-网络关系
// ---------------------------------------------------------------------------

// SDWANRegion 区域/控制器层级 sdwan_region（多级控制器，指标 7/36）
type SDWANRegion struct {
	Base
	ParentID   uint64 `gorm:"column:parent_id;index" json:"parentId,string"`
	Name       string `gorm:"column:name;size:128" json:"name"`
	Code       string `gorm:"column:code;size:64;uniqueIndex" json:"code"`
	Level      int    `gorm:"column:level;index" json:"level"` // 1=总部,2=区域,3=边缘
	PublicURL  string `gorm:"column:public_url;size:255" json:"publicUrl"`
	Controller string `gorm:"column:controller;size:255" json:"controller"`
	Status     int    `gorm:"column:status;index" json:"status"`
	TenantID   uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
}

func (SDWANRegion) TableName() string { return "sdwan_region" }

// SDWANControllerPeer 控制器间同步成员 sdwan_controller_peer（指标 7/36）
type SDWANControllerPeer struct {
	Base
	RegionID     uint64     `gorm:"column:region_id;index" json:"regionId,string"`
	Name         string     `gorm:"column:name;size:128" json:"name"`
	URL          string     `gorm:"column:url;size:255" json:"url"`
	Role         string     `gorm:"column:role;size:32" json:"role"` // parent | peer | child
	Status       int        `gorm:"column:status;index" json:"status"`
	LastSyncAt   *time.Time `gorm:"column:last_sync_at" json:"lastSyncAt"`
	LastVersion  int64      `gorm:"column:last_version" json:"lastVersion"`
	SyncTokenEnc string     `gorm:"column:sync_token_enc;size:512" json:"-"`
	TenantID     uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
}

func (SDWANControllerPeer) TableName() string { return "sdwan_controller_peer" }

// SDWANNetwork 虚拟网络 sdwan_network
//
// 每个虚拟网络拥有独立子网规划、独立 CA/证书体系与独立数据面进程（Nebula），
// 对应指标 13/14/15/16/40/42/45/49。
type SDWANNetwork struct {
	Base
	TenantID      uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name          string `gorm:"column:name;size:128" json:"name"`
	Code          string `gorm:"column:code;size:64;uniqueIndex" json:"code"`
	Kind          string `gorm:"column:kind;size:32;index" json:"kind"` // business|collection|simulation|evaluation|session
	CIDR          string `gorm:"column:cidr;size:64" json:"cidr"`
	DomainID      uint64 `gorm:"column:domain_id;index" json:"domainId,string"`
	CAID          uint64 `gorm:"column:ca_id;index" json:"caId,string"`
	DefaultAction string `gorm:"column:default_action;size:8" json:"defaultAction"` // allow|deny
	RelayEnabled  bool   `gorm:"column:relay_enabled" json:"relayEnabled"`
	Lighthouse    bool   `gorm:"column:lighthouse" json:"lighthouse"`
	MTU           int    `gorm:"column:mtu" json:"mtu"`
	Status        int    `gorm:"column:status;index" json:"status"` // 1=启用 0=停用
	Options       string `gorm:"column:options;type:text" json:"options"`
}

func (SDWANNetwork) TableName() string { return "sdwan_network" }

// SDWANSubnet 子网规划 sdwan_subnet（指标 6/16/27）
type SDWANSubnet struct {
	Base
	TenantID  uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NetworkID uint64 `gorm:"column:network_id;index" json:"networkId,string"`
	Name      string `gorm:"column:name;size:128" json:"name"`
	CIDR      string `gorm:"column:cidr;size:64" json:"cidr"`
	Gateway   string `gorm:"column:gateway;size:64" json:"gateway"`
	Vlan      int    `gorm:"column:vlan" json:"vlan"`
	Kind      string `gorm:"column:kind;size:32" json:"kind"` // virtual|local|session
	AllowInet bool   `gorm:"column:allow_inet" json:"allowInet"`
	DNS       string `gorm:"column:dns;size:255" json:"dns"`
	Status    int    `gorm:"column:status;index" json:"status"`
	Published bool   `gorm:"column:published" json:"published"`
}

func (SDWANSubnet) TableName() string { return "sdwan_subnet" }

// SDWANIPAllocation 虚拟 IP 分配 sdwan_ip_allocation（指标 4/16）
type SDWANIPAllocation struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NetworkID   uint64     `gorm:"column:network_id;index" json:"networkId,string"`
	SubnetID    uint64     `gorm:"column:subnet_id;index" json:"subnetId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	IP          string     `gorm:"column:ip;size:64;index" json:"ip"`
	Status      string     `gorm:"column:status;size:16;index" json:"status"` // allocated|released|reserved
	AllocatedAt time.Time  `gorm:"column:allocated_at" json:"allocatedAt"`
	ReleasedAt  *time.Time `gorm:"column:released_at" json:"releasedAt"`
	// ActiveKey 活跃占用唯一键 "subnet_id:ip"，仅 allocated/reserved 时非 NULL，
	// 释放时置 NULL，由数据库唯一索引兜底并发唯一性。
	ActiveKey *string `gorm:"column:active_key;uniqueIndex:uk_sdwan_ip_allocation_active_key" json:"-"`
}

func (SDWANIPAllocation) TableName() string { return "sdwan_ip_allocation" }

// SDWANNode 节点设备 sdwan_node（指标 4/5/32/34）
type SDWANNode struct {
	Base
	TenantID     uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Name         string     `gorm:"column:name;size:128" json:"name"`
	SN           string     `gorm:"column:sn;size:128;uniqueIndex" json:"sn"`
	DeviceID     string     `gorm:"column:device_id;size:64;index" json:"deviceId"`
	Hostname     string     `gorm:"column:hostname;size:128" json:"hostname"`
	Arch         string     `gorm:"column:arch;size:32" json:"arch"` // x86_64 | arm64
	OS           string     `gorm:"column:os;size:64" json:"os"`     // ubuntu 20.04 ...
	DeviceType   string     `gorm:"column:device_type;size:32" json:"deviceType"`
	RegionID     uint64     `gorm:"column:region_id;index" json:"regionId,string"`
	Site         string     `gorm:"column:site;size:128;index" json:"site"`
	Location     string     `gorm:"column:location;size:255" json:"location"`
	PublicIP     string     `gorm:"column:public_ip;size:64" json:"publicIp"`
	MgmtIP       string     `gorm:"column:mgmt_ip;size:64" json:"mgmtIp"`
	Status       string     `gorm:"column:status;size:16;index" json:"status"` // pending|online|offline|blocked|revoked
	Health       int        `gorm:"column:health" json:"health"`
	AgentVersion string     `gorm:"column:agent_version;size:32" json:"agentVersion"`
	NebulaVer    string     `gorm:"column:nebula_version;size:32" json:"nebulaVersion"`
	Tags         string     `gorm:"column:tags;type:text" json:"tags"`             // JSON 数组
	Attributes   string     `gorm:"column:attributes;type:text" json:"attributes"` // ABAC JSON
	CertSerial   string     `gorm:"column:cert_serial;size:128" json:"certSerial"`
	LastSeen     *time.Time `gorm:"column:last_seen;index" json:"lastSeen"`
	EnrolledAt   *time.Time `gorm:"column:enrolled_at" json:"enrolledAt"`
	EscapeMode   bool       `gorm:"column:escape_mode" json:"escapeMode"`
	RemarkInfo   string     `gorm:"column:remark_info" json:"remarkInfo"`
}

func (SDWANNode) TableName() string { return "sdwan_node" }

// SDWANNodeNetwork 节点加入虚拟网络 sdwan_node_network（指标 2/6/13/14/16）
type SDWANNodeNetwork struct {
	Base
	TenantID      uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID        uint64     `gorm:"column:node_id;uniqueIndex:idx_node_network,priority:1" json:"nodeId,string"`
	NetworkID     uint64     `gorm:"column:network_id;uniqueIndex:idx_node_network,priority:2;index" json:"networkId,string"`
	SubnetID      uint64     `gorm:"column:subnet_id;index" json:"subnetId,string"`
	VirtualIP     string     `gorm:"column:virtual_ip;size:64" json:"virtualIp"`
	Role          string     `gorm:"column:role;size:32" json:"role"` // member|relay|lighthouse
	Tun           string     `gorm:"column:tun;size:32" json:"tun"`
	Status        string     `gorm:"column:status;size:16;index" json:"status"` // joining|active|leaving|left|error
	ConfigVersion int64      `gorm:"column:config_version;index" json:"configVersion"`
	ProcessState  string     `gorm:"column:process_state;size:32" json:"processState"`
	LastHandshake *time.Time `gorm:"column:last_handshake" json:"lastHandshake"`
	JoinedAt      *time.Time `gorm:"column:joined_at" json:"joinedAt"`
	OwnerChanged  *time.Time `gorm:"column:owner_changed_at" json:"ownerChangedAt"`
	Options       string     `gorm:"column:options;type:text" json:"options"`
}

func (SDWANNodeNetwork) TableName() string { return "sdwan_node_network" }

// SDWANNodeLink 节点物理链路 sdwan_node_link（指标 32 有线/4G 主备）
type SDWANNodeLink struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID      uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	Name        string     `gorm:"column:name;size:64" json:"name"`
	Type        string     `gorm:"column:type;size:16" json:"type"` // ethernet|wifi|4g|5g
	Device      string     `gorm:"column:device;size:64" json:"device"`
	Address     string     `gorm:"column:address;size:64" json:"address"`
	Gateway     string     `gorm:"column:gateway;size:64" json:"gateway"`
	Priority    int        `gorm:"column:priority" json:"priority"`
	Active      bool       `gorm:"column:active" json:"active"`
	Status      string     `gorm:"column:status;size:16;index" json:"status"` // up|down|standby
	Signal      int        `gorm:"column:signal" json:"signal"`
	Operator    string     `gorm:"column:operator;size:64" json:"operator"`
	LatencyMS   int        `gorm:"column:latency_ms" json:"latencyMs"`
	LossPct     float64    `gorm:"column:loss_pct" json:"lossPct"`
	LastChange  *time.Time `gorm:"column:last_change" json:"lastChange"`
	LastCheckAt *time.Time `gorm:"column:last_check_at" json:"lastCheckAt"`
}

func (SDWANNodeLink) TableName() string { return "sdwan_node_link" }

// SDWANNodeMetric 节点运行指标 sdwan_node_metric（保留最近数据，供拓扑/看板）
type SDWANNodeMetric struct {
	BaseLite
	TenantID    uint64    `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID      uint64    `gorm:"column:node_id;index" json:"nodeId,string"`
	CPU         float64   `gorm:"column:cpu" json:"cpu"`
	Memory      float64   `gorm:"column:memory" json:"memory"`
	Disk        float64   `gorm:"column:disk" json:"disk"`
	RxBytes     int64     `gorm:"column:rx_bytes" json:"rxBytes"`
	TxBytes     int64     `gorm:"column:tx_bytes" json:"txBytes"`
	Networks    int       `gorm:"column:networks" json:"networks"`
	Uptime      int64     `gorm:"column:uptime" json:"uptime"`
	CollectedAt time.Time `gorm:"column:collected_at;index" json:"collectedAt"`
}

func (SDWANNodeMetric) TableName() string { return "sdwan_node_metric" }

// SDWANEgressMap 出口地址映射 sdwan_egress_map（指标 21）
type SDWANEgressMap struct {
	Base
	TenantID  uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
	NodeID    uint64 `gorm:"column:node_id;index" json:"nodeId,string"`
	NetworkID uint64 `gorm:"column:network_id;index" json:"networkId,string"`
	PrivateIP string `gorm:"column:private_ip;size:64" json:"privateIp"`
	PublicIP  string `gorm:"column:public_ip;size:64" json:"publicIp"`
	PortRange string `gorm:"column:port_range;size:64" json:"portRange"`
	Protocol  string `gorm:"column:protocol;size:16" json:"protocol"`
	Mode      string `gorm:"column:mode;size:16" json:"mode"` // static|dynamic
	Enabled   bool   `gorm:"column:enabled" json:"enabled"`
}

func (SDWANEgressMap) TableName() string { return "sdwan_egress_map" }
