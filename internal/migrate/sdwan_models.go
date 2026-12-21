package migrate

import "github.com/cctomato03/sdwan-controller/internal/model/entity"

// SDWANModels 返回 SDWAN 业务实体清单（SQLite AutoMigrate 使用）。
//
// 生产 MySQL 环境仍以 migrations/*.sql 为准；两者需保持字段一致。
func SDWANModels() []any {
	return []any{
		// 核心：区域、控制器、网络、子网、IPAM、节点
		&entity.SDWANRegion{},
		&entity.SDWANControllerPeer{},
		&entity.SDWANNetwork{},
		&entity.SDWANSubnet{},
		&entity.SDWANIPAllocation{},
		&entity.SDWANNode{},
		&entity.SDWANNodeNetwork{},
		&entity.SDWANNodeLink{},
		&entity.SDWANNodeMetric{},
		&entity.SDWANEgressMap{},
		// Agent 长期令牌：claim 链路在入网成功后写入，缺失会导致 claim 500（no such table）。
		&entity.SDWANNodeToken{},

		// 安全：CA、证书、入网、身份、安全域、策略、临时授权
		&entity.SDWANCA{},
		&entity.SDWANCert{},
		&entity.SDWANEnrollmentToken{},
		&entity.SDWANEnrollment{},
		&entity.SDWANNodeIdentity{},
		&entity.SDWANSecurityDomain{},
		&entity.SDWANPolicy{},
		&entity.SDWANTempGrant{},
		&entity.SDWANEscapeGrant{},

		// 运行：中继、路径、路由、会话、审计追踪、配置下发、数据分区
		&entity.SDWANRelay{},
		&entity.SDWANPath{},
		&entity.SDWANRoute{},
		&entity.SDWANSession{},
		&entity.SDWANTrace{},
		&entity.SDWANConfigDelivery{},
		&entity.SDWANDataRecord{},

		// 流量采集、迁移、HA
		&entity.SDWANTrafficTask{},
		&entity.SDWANTrafficRecord{},
		&entity.SDWANMigration{},
		&entity.SDWANHALease{},

		// 仓储：型号、仓库、库存设备、出入库流水
		&entity.SDWANDeviceModel{},
		&entity.SDWANWarehouse{},
		&entity.SDWANProject{},
		&entity.SDWANInventoryDevice{},
		&entity.SDWANStockMovement{},
	}
}
