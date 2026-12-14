package service

// 本文件把控制面与 Agent 之间的 wire 类型统一指向 internal/protocol。
// 拆分仓库后，Agent 侧持有同一份协议副本；两侧字段与 JSON 标签必须一致。

import "github.com/cctomato03/sdwan-controller/internal/protocol"

// 入网（ZTP）协议。
type SDWANEnrollmentSubmitReq = protocol.EnrollSubmitReq
type SDWANEnrollStatusReq = protocol.EnrollStatusReq
type SDWANEnrollStatusResult = protocol.EnrollStatusResult
type SDWANEnrollClaimReq = protocol.EnrollClaimReq
type SDWANEnrollClaimResult = protocol.EnrollClaimResult
type SDWANNodeCredential = protocol.NodeCredential
type SDWANAgentAuthorization = protocol.AgentAuthorization

// 心跳协议。
type SDWANAgentHeartbeatReq = protocol.HeartbeatReq
type SDWANAgentHeartbeatNetwork = protocol.HeartbeatNetwork
type SDWANAgentHeartbeatResult = protocol.HeartbeatResult

// 配置下发协议。
type SDWANConfigAckReq = protocol.ConfigAckReq
type SDWANAgentConfigReq = protocol.AgentConfigReq
type SDWANAgentConfigResult = protocol.AgentConfigResult

// 凭据刷新协议。
type SDWANAgentCredentialResult = protocol.CredentialResult

// 会话与数据记录协议。
type SDWANSessionCreateReq = protocol.SessionCreateReq
type SDWANSessionRenewReq = protocol.SessionRenewReq
type SDWANDataRecordAppendReq = protocol.DataRecordAppendReq
type SDWANDataRecordBatchReq = protocol.DataRecordBatchReq
type SDWANDataRecordBatchItem = protocol.DataRecordBatchItem
type SDWANDataRecordBatchResp = protocol.DataRecordBatchResp
