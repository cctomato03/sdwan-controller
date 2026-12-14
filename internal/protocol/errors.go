// Package protocol 定义控制面与数据面共享的错误码。
//
// 错误码数值以控制面 pkg/errs 为准（分段见 pkg/errs/sdwan.go 注释）；
// Agent 侧只按 code 判断分支，不解析 message。两侧副本必须保持一致，
// 新增/调整错误码时同步另一侧副本。
package protocol

// Agent/入网协议涉及的错误码（HTTP 响应 body 中的 code 字段）。
//
//	70103  节点被阻断/吊销：Agent 进入 blockedBackoff，等待人工处理
//	70104  入网令牌无效或已过期
//	70105  入网令牌使用次数已耗尽
//	70106  入网阶段不允许该操作（如未审批即领取）
//	70107  节点身份校验失败（SN/DeviceID 与已注册记录不匹配）
//	70110  Agent 长期令牌无效（心跳/拉取时令牌失效）
//	70111  入网凭据已被领取
//	70112  入网尚未就绪（审批未完成/凭据未生成）
//	70208  数据面证书网段已过期：需重新审批/续期/重新领取
//	70605  配置下发记录不存在
const (
	CodeNodeBlocked        = 70103
	CodeEnrollTokenInvalid = 70104
	CodeEnrollTokenUsed    = 70105
	CodeEnrollStageInvalid = 70106
	CodeIdentityMismatch   = 70107
	CodeAgentTokenInvalid  = 70110
	CodeEnrollClaimed      = 70111
	CodeEnrollNotReady     = 70112
	CodeCertNetworksDated  = 70208
	CodeConfigNotFound     = 70605
)
