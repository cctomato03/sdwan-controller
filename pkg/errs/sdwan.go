package errs

// ---------- SDWAN 业务 7xxxx ----------
//
// 分段约定与 docs/04-权限模型与API规范.md 保持一致：
//
//	70001~70009  网络 / 子网 / IPAM
//	70101~70113  节点 / 入网 / 身份
//	70201~70209  PKI / 证书
//	70301~70309  策略 / 授权
//	70401~70409  中继 / 路径 / 路由
//	70501~70509  会话 / 逃生
//	70601~70609  配置下发 / 同步 / HA
//	70701~70709  库存 / 仓储 / 项目
//	70801~70809  流量采集
var (
	// 网络与 IPAM
	ErrNetworkNotFound = New(70001, "虚拟网络不存在")
	ErrNetworkDisabled = New(70002, "虚拟网络已停用")
	ErrSubnetNotFound  = New(70003, "子网不存在")
	ErrSubnetOverlap   = New(70004, "子网网段与已有子网重叠")
	ErrSubnetExhausted = New(70005, "子网地址池已耗尽")
	ErrIPInvalid       = New(70006, "IP 地址不在子网范围内")
	ErrIPInUse         = New(70007, "IP 地址已被占用")
	ErrNetworkHasNodes = New(70008, "虚拟网络下仍存在节点，无法删除")

	// 节点与入网
	ErrNodeNotFound        = New(70101, "节点不存在")
	ErrNodeOffline         = New(70102, "节点离线")
	ErrNodeBlocked         = New(70103, "节点已被阻断")
	ErrEnrollTokenInvalid  = New(70104, "入网令牌无效或已过期")
	ErrEnrollTokenUsed     = New(70105, "入网令牌使用次数已耗尽")
	ErrEnrollStageInvalid  = New(70106, "入网阶段不允许该操作")
	ErrIdentityMismatch    = New(70107, "节点身份校验失败")
	ErrCertMismatch        = New(70108, "证书与节点身份不匹配")
	ErrNodeNetworkNotFound = New(70109, "节点未加入该虚拟网络")
	ErrAgentTokenInvalid   = New(70110, "Agent 令牌无效")
	ErrEnrollClaimed       = New(70111, "入网凭据已被领取")
	ErrEnrollNotReady      = New(70112, "入网尚未就绪")
	ErrEnrollSignature     = New(70113, "入网请求签名校验失败")

	// PKI
	ErrCANotFound       = New(70201, "CA 不存在")
	ErrCAExists         = New(70202, "该虚拟网络已存在 CA")
	ErrCertNotFound     = New(70203, "证书不存在")
	ErrCertRevoked      = New(70204, "证书已吊销")
	ErrCertExpired      = New(70205, "证书已过期")
	ErrCertIssueFailed  = New(70206, "证书签发失败")
	ErrCertVerifyFailed = New(70207, "证书校验失败")
	// ErrCertNetworksOutdated 数据面证书声明的网段与当前网络/子网/虚拟 IP 不一致，
	// Nebula 会拒绝加载配置；需重新审批、续期，或由 Agent 重新领取触发重签。
	ErrCertNetworksOutdated = New(70208, "数据面证书网段已过期，请重新审批或续期节点证书")

	// 策略
	ErrPolicyNotFound = New(70301, "策略不存在")
	ErrPolicyConflict = New(70302, "策略与已有规则冲突")
	ErrDomainNotFound = New(70303, "安全域不存在")
	ErrDomainDenied   = New(70304, "跨安全域访问被拒绝")
	ErrGrantExpired   = New(70305, "临时授权已过期")
	ErrGrantNotFound  = New(70306, "临时授权不存在")

	// 中继 / 路径
	ErrRelayNotFound    = New(70401, "中继节点不存在")
	ErrRelayUnavailable = New(70402, "无可用中继节点")
	ErrPathNotFound     = New(70403, "路径不存在")
	ErrRouteNotFound    = New(70404, "路由不存在")

	// 会话 / 逃生
	ErrSessionNotFound  = New(70501, "会话不存在")
	ErrSessionExpired   = New(70502, "会话已过期")
	ErrEscapeNotAllowed = New(70503, "当前不允许进入逃生模式")

	// 配置 / 同步 / HA
	ErrConfigVersion          = New(70601, "配置版本冲突")
	ErrSyncFailed             = New(70602, "控制器同步失败")
	ErrNotLeader              = New(70603, "当前控制器不是主控节点")
	ErrTraceChainBroken       = New(70604, "审计哈希链校验失败")
	ErrConfigDeliveryNotFound = New(70605, "配置下发记录不存在")
	ErrRegionNotFound         = New(70606, "区域不存在")
	ErrControllerPeerNotFound = New(70609, "控制器对等体不存在")
	ErrHALeaseBusy            = New(70607, "区域领导租约已被占用")
	ErrHALeaseLost            = New(70608, "区域领导租约已失效")

	// 仓储
	ErrInventoryNotFound  = New(70701, "库存设备不存在")
	ErrInventoryExists    = New(70702, "设备标识已存在")
	ErrInventoryStatus    = New(70703, "设备当前状态不允许该操作")
	ErrInventoryRequired  = New(70704, "设备未在库存台账登记，禁止入网")
	ErrInventoryModel     = New(70705, "设备型号不存在或已停用")
	ErrInventoryWarehouse = New(70706, "仓库不存在或已停用")
	ErrProjectNotFound    = New(70707, "项目不存在或已停用")

	// 流量采集
	ErrTrafficTaskNotFound = New(70801, "流量采集任务不存在")
	ErrTrafficTaskStatus   = New(70802, "流量采集任务状态不允许该操作")
)
