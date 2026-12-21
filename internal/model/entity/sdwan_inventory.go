package entity

import "time"

// SDWANDeviceModel 设备型号（仓储管理）。
type SDWANDeviceModel struct {
	Base
	TenantID    uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Code        string `gorm:"column:code;size:64;index" json:"code"`
	Name        string `gorm:"column:name;size:128" json:"name"`
	Vendor      string `gorm:"column:vendor;size:128" json:"vendor"`
	CPU         string `gorm:"column:cpu;size:128" json:"cpu"`
	MemoryGB    int    `gorm:"column:memory_gb" json:"memoryGb"`
	StorageGB   int    `gorm:"column:storage_gb" json:"storageGb"`
	Ports       string `gorm:"column:ports;size:255" json:"ports"`
	OS          string `gorm:"column:os;size:64" json:"os"`
	Firmware    string `gorm:"column:firmware;size:64" json:"firmware"`
	Description string `gorm:"column:description;size:512" json:"description"`
	Status      int    `gorm:"column:status" json:"status"`
}

func (SDWANDeviceModel) TableName() string { return "sdwan_device_model" }

// SDWANWarehouse 仓库/库位。
type SDWANWarehouse struct {
	Base
	TenantID uint64 `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Code     string `gorm:"column:code;size:64;index" json:"code"`
	Name     string `gorm:"column:name;size:128" json:"name"`
	Location string `gorm:"column:location;size:255" json:"location"`
	Contact  string `gorm:"column:contact;size:128" json:"contact"`
	Phone    string `gorm:"column:phone;size:32" json:"phone"`
	Status   int    `gorm:"column:status" json:"status"`
}

func (SDWANWarehouse) TableName() string { return "sdwan_warehouse" }

// SDWANInventoryDevice 设备库存台账。
//
// DeviceID 是设备出厂/首次安装时生成并持久化的不可变标识，用于库存、入网和
// Agent 管理端三方对账；SN 作为辅助校验。
type SDWANInventoryDevice struct {
	Base
	TenantID      uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	DeviceID      string     `gorm:"column:device_id;size:64;index" json:"deviceId"`
	SN            string     `gorm:"column:sn;size:128;index" json:"sn"`
	ModelID       uint64     `gorm:"column:model_id;index" json:"modelId,string"`
	ModelCode     string     `gorm:"column:model_code;size:64" json:"modelCode"`
	WarehouseID   uint64     `gorm:"column:warehouse_id;index" json:"warehouseId,string"`
	WarehouseCode string     `gorm:"column:warehouse_code;size:64" json:"warehouseCode"`
	Status        string     `gorm:"column:status;size:24;index" json:"status"` // in_stock|reserved|shipped|deployed|returned|scrapped
	Project       string     `gorm:"column:project;size:128;index" json:"project"`
	ProjectID     uint64     `gorm:"column:project_id;index" json:"projectId,string"`
	Customer      string     `gorm:"column:customer;size:128" json:"customer"`
	BatchNo       string     `gorm:"column:batch_no;size:64;index" json:"batchNo"`
	PurchaseAt    *time.Time `gorm:"column:purchase_at" json:"purchaseAt"`
	WarrantyUntil *time.Time `gorm:"column:warranty_until" json:"warrantyUntil"`
	NodeID        uint64     `gorm:"column:node_id;index" json:"nodeId,string"`
	AgentVersion  string     `gorm:"column:agent_version;size:32" json:"agentVersion"`
	Firmware      string     `gorm:"column:firmware;size:64" json:"firmware"`
	LastSeen      *time.Time `gorm:"column:last_seen" json:"lastSeen"`
	RemarkInfo    string     `gorm:"column:remark_info;size:512" json:"remarkInfo"`
}

func (SDWANInventoryDevice) TableName() string { return "sdwan_inventory_device" }

// SDWANStockMovement 出入库/调拨流水。
type SDWANStockMovement struct {
	Base
	TenantID      uint64    `gorm:"column:tenant_id;index" json:"tenantId,string"`
	InventoryID   uint64    `gorm:"column:inventory_id;index" json:"inventoryId,string"`
	DeviceID      string    `gorm:"column:device_id;size:64;index" json:"deviceId"`
	SN            string    `gorm:"column:sn;size:128" json:"sn"`
	Kind          string    `gorm:"column:kind;size:24;index" json:"kind"` // inbound|outbound|transfer|return|scrap|deploy
	FromWarehouse uint64    `gorm:"column:from_warehouse_id" json:"fromWarehouseId,string"`
	ToWarehouse   uint64    `gorm:"column:to_warehouse_id" json:"toWarehouseId,string"`
	Project       string    `gorm:"column:project;size:128" json:"project"`
	ProjectID     uint64    `gorm:"column:project_id;index" json:"projectId,string"`
	Operator      string    `gorm:"column:operator;size:64" json:"operator"`
	Reason        string    `gorm:"column:reason;size:255" json:"reason"`
	OccurredAt    time.Time `gorm:"column:occurred_at;index" json:"occurredAt"`
}

func (SDWANStockMovement) TableName() string { return "sdwan_stock_movement" }

// SDWANProject 项目档案：设备出库/预留时归属的项目，用于按项目统计与追溯。
//
// 库存设备的 Project 字段保存项目名称（便于历史数据兼容与流水留痕），
// ProjectID 指向本表，便于改名后按 ID 关联。
type SDWANProject struct {
	Base
	TenantID    uint64     `gorm:"column:tenant_id;index" json:"tenantId,string"`
	Code        string     `gorm:"column:code;size:64;index" json:"code"`
	Name        string     `gorm:"column:name;size:128;index" json:"name"`
	Customer    string     `gorm:"column:customer;size:128" json:"customer"`
	Owner       string     `gorm:"column:owner;size:64" json:"owner"`
	Contact     string     `gorm:"column:contact;size:128" json:"contact"`
	Phone       string     `gorm:"column:phone;size:32" json:"phone"`
	Location    string     `gorm:"column:location;size:255" json:"location"`
	Description string     `gorm:"column:description;size:512" json:"description"`
	Status      int        `gorm:"column:status" json:"status"` // 1 启用 | 0 停用
	StartedAt   *time.Time `gorm:"column:started_at" json:"startedAt"`
	EndedAt     *time.Time `gorm:"column:ended_at" json:"endedAt"`
}

func (SDWANProject) TableName() string { return "sdwan_project" }
