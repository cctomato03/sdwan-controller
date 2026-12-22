/**
 * SDWAN 控制面管理接口。
 *
 * 说明：
 * - 后端分页参数为 page / pageSize，前端表格统一使用 current / size，这里复用 toPageQuery / toTablePage。
 * - 后端雪花 ID 使用 uint64 并带 `,string` 标签，前端统一按 string 处理。
 * - 审批节点、创建入网令牌中的 networkIds 是 []uint64（元素没有 `,string` 标签），
 *   必须发送 JSON 数字数组；这里用原始 JSON 文本 + 显式 Content-Type 绕过请求拦截器的 stringify。
 */
import request from '@/utils/http'
import { toPageQuery, toTablePage } from '@/api/business'

/** 公共基础字段（entity.Base） */
export interface SdwanBaseEntity {
  id: string
  createBy?: string
  createTime?: string
  updateBy?: string
  updateTime?: string | null
  remark?: string
}

/** 公共基础字段（entity.BaseLite） */
export interface SdwanBaseLiteEntity {
  id: string
  createTime?: string
  updateTime?: string | null
  remark?: string
}

/** 将字符串/数字 ID 数组序列化为 JSON 数字字面量数组，避免雪花 ID 丢精度 */
function uint64ArrayJson(ids: Array<string | number> | undefined | null): string {
  const values = (ids || [])
    .map((id) => String(id).trim())
    .filter((id) => /^\d+$/.test(id))
  return `[${values.join(',')}]`
}

/** 原始 JSON POST，保留 number 字面量（用于 []uint64 请求体） */
function postRawJson<T>(options: {
  url: string
  body: string
  successMessage?: string
}): Promise<T> {
  return request.post<T>({
    url: options.url,
    data: options.body,
    headers: { 'Content-Type': 'application/json' },
    successMessage: options.successMessage,
    showSuccessMessage: Boolean(options.successMessage)
  })
}

// ---------------------------------------------------------------------------
// 虚拟网络
// ---------------------------------------------------------------------------

export interface SdwanNetwork extends SdwanBaseEntity {
  tenantId?: string
  name: string
  code: string
  kind?: string
  cidr: string
  domainId?: string
  caId?: string
  defaultAction?: string
  relayEnabled?: boolean
  lighthouse?: boolean
  mtu?: number
  status?: number
  options?: string
}

export interface SdwanNetworkPayload {
  name: string
  code: string
  kind: string
  cidr: string
  domainId?: string
  caId?: string
  defaultAction: string
  relayEnabled: boolean
  lighthouse: boolean
  mtu: number
  status: number
  options?: string
  remark?: string
}

export function fetchSdwanNetworks(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanNetwork>> {
  return request
    .get<WebBasic.Page<SdwanNetwork>>({ url: '/api/v1/sdwan/networks', params: toPageQuery(params) })
    .then(toTablePage)
}

export function fetchSdwanNetwork(id: string) {
  return request.get<SdwanNetwork>({ url: `/api/v1/sdwan/networks/${id}` })
}

export function createSdwanNetwork(data: SdwanNetworkPayload) {
  return request.post<{ id: string }>({
    url: '/api/v1/sdwan/networks',
    params: data,
    successMessage: '虚拟网络创建成功',
    showSuccessMessage: true
  })
}

export function updateSdwanNetwork(id: string, data: SdwanNetworkPayload) {
  return request.put<SdwanNetwork>({
    url: `/api/v1/sdwan/networks/${id}`,
    params: data,
    successMessage: '虚拟网络更新成功',
    showSuccessMessage: true
  })
}

export function deleteSdwanNetwork(id: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/networks/${id}`,
    successMessage: '虚拟网络删除成功',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 子网
// ---------------------------------------------------------------------------

export interface SdwanSubnet extends SdwanBaseEntity {
  tenantId?: string
  networkId: string
  name: string
  cidr: string
  gateway?: string
  vlan?: number
  kind?: string
  allowInet?: boolean
  dns?: string
  status?: number
  published?: boolean
}

export interface SdwanSubnetPayload {
  name: string
  cidr: string
  gateway: string
  vlan: number
  kind: string
  allowInet: boolean
  dns: string
  status: number
  published: boolean
  remark?: string
}

/** 子网列表不分页，返回数组 */
export function fetchSdwanSubnets(networkId: string) {
  return request.get<SdwanSubnet[]>({ url: `/api/v1/sdwan/networks/${networkId}/subnets` })
}

export function createSdwanSubnet(networkId: string, data: SdwanSubnetPayload) {
  return request.post<SdwanSubnet>({
    url: `/api/v1/sdwan/networks/${networkId}/subnets`,
    params: data,
    successMessage: '子网创建成功',
    showSuccessMessage: true
  })
}

export function updateSdwanSubnet(networkId: string, subnetId: string, data: SdwanSubnetPayload) {
  return request.put<SdwanSubnet>({
    url: `/api/v1/sdwan/networks/${networkId}/subnets/${subnetId}`,
    params: data,
    successMessage: '子网更新成功',
    showSuccessMessage: true
  })
}

export function deleteSdwanSubnet(networkId: string, subnetId: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/networks/${networkId}/subnets/${subnetId}`,
    successMessage: '子网删除成功',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 节点
// ---------------------------------------------------------------------------

export interface SdwanNode extends SdwanBaseEntity {
  tenantId?: string
  name: string
  sn: string
  hostname?: string
  arch?: string
  os?: string
  deviceType?: string
  regionId?: string
  site?: string
  location?: string
  publicIp?: string
  mgmtIp?: string
  status?: string
  health?: number
  agentVersion?: string
  nebulaVersion?: string
  tags?: string
  attributes?: string
  certSerial?: string
  lastSeen?: string | null
  enrolledAt?: string | null
  escapeMode?: boolean
  remarkInfo?: string
}

export interface SdwanNodePayload {
  name: string
  sn: string
  hostname: string
  arch: string
  os: string
  deviceType: string
  regionId?: string
  site: string
  location: string
  publicIp: string
  mgmtIp: string
  tags: string
  attributes: string
  remarkInfo: string
  status: string
  remark?: string
}

export function fetchSdwanNodes(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanNode>> {
  return request
    .get<WebBasic.Page<SdwanNode>>({ url: '/api/v1/sdwan/nodes', params: toPageQuery(params) })
    .then(toTablePage)
}

export function fetchSdwanNode(id: string) {
  return request.get<SdwanNode>({ url: `/api/v1/sdwan/nodes/${id}` })
}

export function createSdwanNode(data: SdwanNodePayload) {
  return request.post<{ id: string }>({
    url: '/api/v1/sdwan/nodes',
    params: data,
    successMessage: '节点创建成功',
    showSuccessMessage: true
  })
}

export function updateSdwanNode(id: string, data: SdwanNodePayload) {
  return request.put<SdwanNode>({
    url: `/api/v1/sdwan/nodes/${id}`,
    params: data,
    successMessage: '节点更新成功',
    showSuccessMessage: true
  })
}

export function deleteSdwanNode(id: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/nodes/${id}`,
    successMessage: '节点删除成功',
    showSuccessMessage: true
  })
}

export interface SdwanNodeCredential {
  networkId: string
  nodeId: string
  kind: string
  serial: string
  fingerprint: string
  certPem: string
  keyPem: string
  caPem: string
  virtualIp?: string
  notAfter?: string | null
}

export interface SdwanEnrollment extends SdwanBaseEntity {
  tenantId?: string
  nodeId?: string
  tokenId?: string
  sn?: string
  stage?: string
  checkpoint?: string
  clientIp?: string
  agentArch?: string
  lastError?: string
  completedAt?: string | null
  claimedAt?: string | null
  claimedIp?: string
}

/** 出口地址映射（指标 21，sdwan_route kind=inet） */
export interface SdwanEgressRoute extends SdwanBaseEntity {
  tenantId?: string
  nodeId?: string
  networkId: string
  cidr: string
  kind: string
  nexthop: string
  metric: number
  published: boolean
  policy: string
  status: string
}

export interface SdwanEgressRoutePayload {
  cidr: string
  nexthop: string
  metric?: number
  remark?: string
}

export function fetchSdwanEgressRoutes(networkId: string) {
  return request.get<SdwanEgressRoute[]>({
    url: `/api/v1/sdwan/networks/${networkId}/egress`
  })
}

export function createSdwanEgressRoute(networkId: string, data: SdwanEgressRoutePayload) {
  return request.post<SdwanEgressRoute>({
    url: `/api/v1/sdwan/networks/${networkId}/egress`,
    data,
    successMessage: '出口映射已添加'
  })
}

export function deleteSdwanEgressRoute(networkId: string, routeId: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/networks/${networkId}/egress`,
    params: { routeId },
    successMessage: '出口映射已删除'
  })
}

export interface SdwanApproveNodeResult {
  node: SdwanNode
  enrollment?: SdwanEnrollment
  credentials?: SdwanNodeCredential[]
  mgmt?: SdwanNodeCredential
}

export interface SdwanApproveNodePayload {
  networkIds: string[]
  role?: string
  lifetimeDays?: number
  remark?: string
}

export function approveSdwanNode(id: string, data: SdwanApproveNodePayload) {
  const body =
    `{"networkIds":${uint64ArrayJson(data.networkIds)},` +
    `"role":${JSON.stringify(data.role || '')},` +
    `"lifetimeDays":${Number(data.lifetimeDays) || 0},` +
    `"remark":${JSON.stringify(data.remark || '')}}`
  return postRawJson<SdwanApproveNodeResult>({
    url: `/api/v1/sdwan/nodes/${id}/approve`,
    body,
    successMessage: '节点审批完成'
  })
}

/**
 * 配置/清除节点的强制中继路径（relayNodeId 传空或 0 表示取消强制）
 */
export function setSdwanForcedRelay(nodeId: string, networkId: string, relayNodeId: string) {
  return postRawJson<void>({
    url: `/api/v1/sdwan/nodes/${nodeId}/networks/${networkId}/relay`,
    body: `{"relayNodeId":${JSON.stringify(String(relayNodeId || '0'))}}`,
    successMessage: '强制中继已更新'
  })
}

export function blockSdwanNode(id: string, reason: string) {
  return request.post<void>({
    url: `/api/v1/sdwan/nodes/${id}/block`,
    params: { reason },
    successMessage: '节点已阻断',
    showSuccessMessage: true
  })
}

export function renewSdwanNodeCert(id: string, data: { networkId?: string; lifetimeDays?: number }) {
  return request.post<SdwanNodeCredential>({
    url: `/api/v1/sdwan/nodes/${id}/renew`,
    params: data,
    successMessage: '节点证书续期成功',
    showSuccessMessage: true
  })
}

export function revokeSdwanNode(id: string) {
  return request.post<void>({
    url: `/api/v1/sdwan/nodes/${id}/revoke`,
    successMessage: '节点已吊销',
    showSuccessMessage: true
  })
}

export interface SdwanNodeToken extends SdwanBaseEntity {
  tenantId?: string
  nodeId?: string
  name?: string
  tokenHint?: string
  status?: string
  expiresAt?: string | null
  lastUsedAt?: string | null
  revokedAt?: string | null
}

export interface SdwanAgentTokenIssued {
  token: SdwanNodeToken
  plainToken: string
}

export function rotateSdwanNodeAgentToken(
  id: string,
  data: { name?: string; expiresInDays?: number }
) {
  return request.post<SdwanAgentTokenIssued>({
    url: `/api/v1/sdwan/nodes/${id}/agent-token`,
    params: data,
    successMessage: 'Agent 令牌轮换成功',
    showSuccessMessage: true
  })
}

export interface SdwanEnrollmentTokenIssued {
  token: SdwanEnrollmentToken
  plainToken: string
}

export interface SdwanClaimRearmResult {
  node: SdwanNode
  enrollment?: SdwanEnrollment
  enrollmentToken?: SdwanEnrollmentTokenIssued
}

export function rearmSdwanNodeClaim(id: string, tokenId?: string) {
  return request.post<SdwanClaimRearmResult>({
    url: `/api/v1/sdwan/nodes/${id}/claim-rearm`,
    params: tokenId ? { tokenId } : {},
    successMessage: '入网领取机会已重新发放',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 入网令牌
// ---------------------------------------------------------------------------

export interface SdwanEnrollmentToken extends SdwanBaseEntity {
  tenantId?: string
  name?: string
  tokenHint?: string
  nodeHint?: string
  networkIds?: string
  role?: string
  maxUses?: number
  usedCount?: number
  expiresAt?: string | null
  status?: string
}

export interface SdwanEnrollmentTokenPayload {
  name: string
  nodeHint?: string
  networkIds: string[]
  role?: string
  maxUses?: number
  expiresInHours?: number
}

export function fetchSdwanEnrollmentTokens(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanEnrollmentToken>> {
  return request
    .get<WebBasic.Page<SdwanEnrollmentToken>>({
      url: '/api/v1/sdwan/enrollment/tokens',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function createSdwanEnrollmentToken(data: SdwanEnrollmentTokenPayload) {
  const body =
    `{"name":${JSON.stringify(data.name || '')},` +
    `"nodeHint":${JSON.stringify(data.nodeHint || '')},` +
    `"networkIds":${uint64ArrayJson(data.networkIds)},` +
    `"role":${JSON.stringify(data.role || '')},` +
    `"maxUses":${Number(data.maxUses) || 0},` +
    `"expiresInHours":${Number(data.expiresInHours) || 0}}`
  return postRawJson<SdwanEnrollmentTokenIssued>({
    url: '/api/v1/sdwan/enrollment/tokens',
    body,
    successMessage: '入网令牌签发成功'
  })
}

export function deleteSdwanEnrollmentToken(id: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/enrollment/tokens/${id}`,
    successMessage: '入网令牌已吊销',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 证书
// ---------------------------------------------------------------------------

export interface SdwanCert extends SdwanBaseEntity {
  tenantId?: string
  networkId?: string
  caId?: string
  nodeId?: string
  serial?: string
  subject?: string
  kind?: string
  fingerprint?: string
  certPem?: string
  org?: string
  networks?: string
  groups?: string
  permissions?: string
  notBefore?: string | null
  notAfter?: string | null
  status?: string
  revokeReason?: string
  revokedAt?: string | null
  renewedFrom?: string
}

export function fetchSdwanCerts(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanCert>> {
  return request
    .get<WebBasic.Page<SdwanCert>>({ url: '/api/v1/sdwan/certs', params: toPageQuery(params) })
    .then(toTablePage)
}

// ---------------------------------------------------------------------------
// 配置下发
// ---------------------------------------------------------------------------

export interface SdwanConfigDelivery extends SdwanBaseLiteEntity {
  tenantId?: string
  nodeId?: string
  networkId?: string
  version?: number
  kind?: string
  payload?: string
  signature?: string
  status?: string
  deliveredAt?: string | null
  ackedAt?: string | null
  error?: string
}

export interface SdwanConfigBundle {
  nodeId: string
  networkId: string
  deliveryId: string
  version: number
  fingerprint: string
  payload: string
  unchanged: boolean
}

export function fetchSdwanConfigDeliveries(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanConfigDelivery>> {
  return request
    .get<WebBasic.Page<SdwanConfigDelivery>>({
      url: '/api/v1/sdwan/config/deliveries',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function compileSdwanNodeConfig(data: {
  nodeId: string
  networkId: string
  rootDir?: string
}) {
  return request.post<SdwanConfigBundle>({
    url: '/api/v1/sdwan/config/compile',
    params: data,
    successMessage: '配置编译完成',
    showSuccessMessage: true
  })
}

export function deliverSdwanConfig(id: string) {
  return request.post<SdwanConfigDelivery>({
    url: `/api/v1/sdwan/config/deliveries/${id}/deliver`,
    successMessage: '配置已下发',
    showSuccessMessage: true
  })
}

export function ackSdwanConfigDelivery(
  id: string,
  data: { version: number; success: boolean; error?: string }
) {
  return request.post<void>({
    url: `/api/v1/sdwan/config/deliveries/${id}/ack`,
    params: { deliveryId: id, ...data },
    successMessage: '回执已记录',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 安全域 / 访问策略
// ---------------------------------------------------------------------------

export interface SdwanSecurityDomain extends SdwanBaseEntity {
  tenantId?: string
  name: string
  code: string
  defaultAction?: string
  priority?: number
  zeroTrust?: boolean
  description?: string
}

export interface SdwanSecurityDomainPayload {
  name: string
  code: string
  defaultAction: string
  priority: number
  zeroTrust: boolean
  description: string
  remark?: string
}

export function fetchSdwanSecurityDomains(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanSecurityDomain>> {
  return request
    .get<WebBasic.Page<SdwanSecurityDomain>>({
      url: '/api/v1/sdwan/security-domains',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function createSdwanSecurityDomain(data: SdwanSecurityDomainPayload) {
  return request.post<SdwanSecurityDomain>({
    url: '/api/v1/sdwan/security-domains',
    params: data,
    successMessage: '安全域创建成功',
    showSuccessMessage: true
  })
}

export function updateSdwanSecurityDomain(id: string, data: SdwanSecurityDomainPayload) {
  return request.put<SdwanSecurityDomain>({
    url: `/api/v1/sdwan/security-domains/${id}`,
    params: data,
    successMessage: '安全域更新成功',
    showSuccessMessage: true
  })
}

export function deleteSdwanSecurityDomain(id: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/security-domains/${id}`,
    successMessage: '安全域删除成功',
    showSuccessMessage: true
  })
}

export interface SdwanPolicy extends SdwanBaseEntity {
  tenantId?: string
  name: string
  kind?: string
  srcDomain?: string
  dstDomain?: string
  srcCidr?: string
  dstCidr?: string
  protocol?: string
  ports?: string
  action?: string
  priority?: number
  subject?: string
  networkIds?: string
  enabled?: boolean
  validFrom?: string | null
  validTo?: string | null
  version?: number
  source?: string
}

export interface SdwanPolicyPayload {
  name: string
  kind: string
  srcDomain?: string
  dstDomain?: string
  srcCidr: string
  dstCidr: string
  protocol: string
  ports: string
  action: string
  priority: number
  subject: string
  networkIds: string
  enabled: boolean
  validFrom?: string
  validTo?: string
  remark?: string
}

export function fetchSdwanPolicies(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanPolicy>> {
  return request
    .get<WebBasic.Page<SdwanPolicy>>({ url: '/api/v1/sdwan/policies', params: toPageQuery(params) })
    .then(toTablePage)
}

export function createSdwanPolicy(data: SdwanPolicyPayload) {
  return request.post<SdwanPolicy>({
    url: '/api/v1/sdwan/policies',
    params: data,
    successMessage: '策略创建成功',
    showSuccessMessage: true
  })
}

export function updateSdwanPolicy(id: string, data: SdwanPolicyPayload) {
  return request.put<SdwanPolicy>({
    url: `/api/v1/sdwan/policies/${id}`,
    params: data,
    successMessage: '策略更新成功',
    showSuccessMessage: true
  })
}

export function deleteSdwanPolicy(id: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/policies/${id}`,
    successMessage: '策略删除成功',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 临时授权 / 逃生授权
// ---------------------------------------------------------------------------

export interface SdwanTempGrant extends SdwanBaseEntity {
  tenantId?: string
  name: string
  policyId?: string
  nodeId?: string
  srcCidr?: string
  dstCidr?: string
  protocol?: string
  ports?: string
  reason?: string
  approvedBy?: string
  validFrom?: string | null
  validTo?: string | null
  status?: string
  reclaimedAt?: string | null
  scope?: string
}

export interface SdwanTempGrantPayload {
  name: string
  policyId?: string
  nodeId?: string
  srcCidr: string
  dstCidr: string
  protocol: string
  ports: string
  reason: string
  scope: string
  validFrom?: string
  validTo?: string
  remark?: string
}

export function fetchSdwanTempGrants(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanTempGrant>> {
  return request
    .get<WebBasic.Page<SdwanTempGrant>>({
      url: '/api/v1/sdwan/temp-grants',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function createSdwanTempGrant(data: SdwanTempGrantPayload) {
  return request.post<SdwanTempGrant>({
    url: '/api/v1/sdwan/temp-grants',
    params: data,
    successMessage: '临时授权创建成功',
    showSuccessMessage: true
  })
}

export function revokeSdwanTempGrant(id: string) {
  return request.post<void>({
    url: `/api/v1/sdwan/temp-grants/${id}/revoke`,
    successMessage: '临时授权已撤销',
    showSuccessMessage: true
  })
}

export interface SdwanEscapeGrant extends SdwanBaseEntity {
  tenantId?: string
  nodeId: string
  reason?: string
  scope?: string
  validFrom?: string | null
  validTo?: string | null
  status?: string
  reclaimedAt?: string | null
  approvedBy?: string
}

export interface SdwanEscapeGrantPayload {
  nodeId: string
  reason: string
  scope?: string
  validFrom?: string
  validTo?: string
  remark?: string
}

export function fetchSdwanEscapeGrants(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanEscapeGrant>> {
  return request
    .get<WebBasic.Page<SdwanEscapeGrant>>({
      url: '/api/v1/sdwan/escape-grants',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function createSdwanEscapeGrant(data: SdwanEscapeGrantPayload) {
  return request.post<SdwanEscapeGrant>({
    url: '/api/v1/sdwan/escape-grants',
    params: data,
    successMessage: '逃生授权创建成功',
    showSuccessMessage: true
  })
}

export function revokeSdwanEscapeGrant(id: string) {
  return request.post<void>({
    url: `/api/v1/sdwan/escape-grants/${id}/revoke`,
    successMessage: '逃生授权已撤销',
    showSuccessMessage: true
  })
}

export function reclaimSdwanGrants() {
  return request.post<{ reclaimed: number }>({
    url: '/api/v1/sdwan/grants/reclaim',
    successMessage: '过期授权回收完成',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 会话
// ---------------------------------------------------------------------------

export interface SdwanSession extends SdwanBaseEntity {
  tenantId?: string
  name?: string
  userId?: string
  nodeId?: string
  networkId?: string
  subnetId?: string
  virtualIp?: string
  sessionKey?: string
  survivalSec?: number
  startedAt?: string | null
  expiresAt?: string | null
  renewedAt?: string | null
  reclaimedAt?: string | null
  status?: string
  isolationOk?: boolean
  config?: string
}

export function fetchSdwanSessions(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanSession>> {
  return request
    .get<WebBasic.Page<SdwanSession>>({
      url: '/api/v1/sdwan/sessions',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function fetchSdwanSession(id: string) {
  return request.get<SdwanSession>({ url: `/api/v1/sdwan/sessions/${id}` })
}

export function kickSdwanSession(id: string) {
  return request.post<SdwanSession>({
    url: `/api/v1/sdwan/sessions/${id}/kick`,
    successMessage: '会话已强制下线',
    showSuccessMessage: true
  })
}

export function fetchSdwanSessionTrace(
  id: string,
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanTrace>> {
  return request
    .get<WebBasic.Page<SdwanTrace>>({
      url: `/api/v1/sdwan/sessions/${id}/trace`,
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function reclaimSdwanSessions() {
  return request.post<{ reclaimed: number }>({
    url: '/api/v1/sdwan/sessions/reclaim',
    successMessage: '过期会话回收完成',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 审计
// ---------------------------------------------------------------------------

export interface SdwanTrace extends SdwanBaseLiteEntity {
  tenantId?: string
  traceId?: string
  msgId?: string
  parentMsgId?: string
  networkId?: string
  nodeId?: string
  stage?: string
  decision?: string
  subject?: string
  detail?: string
  seq?: number
  prevHash?: string
  hash?: string
  occurredAt?: string | null
}

export interface SdwanDataRecord extends SdwanBaseLiteEntity {
  tenantId?: string
  nodeId?: string
  networkId?: string
  kind?: string
  payload?: string
  hash?: string
  occurredAt?: string | null
}

export interface SdwanTraceVerifyResult {
  tenantId?: string
  total: number
  headSeq: number
  headHash: string
  valid?: boolean
  ok?: boolean
  brokenSeq?: number
  brokenRecordId?: string
  expectedPrevHash?: string
  actualPrevHash?: string
  expectedHash?: string
  actualHash?: string
  reason?: string
  message?: string
}

export function fetchSdwanTraces(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanTrace>> {
  return request
    .get<WebBasic.Page<SdwanTrace>>({
      url: '/api/v1/sdwan/audit/traces',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function verifySdwanTraceChain() {
  return request.post<SdwanTraceVerifyResult>({
    url: '/api/v1/sdwan/audit/verify'
  })
}

export function fetchSdwanDataRecords(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanDataRecord>> {
  return request
    .get<WebBasic.Page<SdwanDataRecord>>({
      url: '/api/v1/sdwan/audit/data-records',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

// ---------------------------------------------------------------------------
// 多级控制器 / HA
// ---------------------------------------------------------------------------

export interface SdwanRegion extends SdwanBaseEntity {
  parentId?: string
  name: string
  code: string
  level?: number
  publicUrl?: string
  controller?: string
  status?: number
  tenantId?: string
}

export interface SdwanRegionPayload {
  parentId?: string
  name: string
  code: string
  level: number
  publicUrl: string
  controller: string
  status: number
  remark?: string
}

export function fetchSdwanRegions(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanRegion>> {
  return request
    .get<WebBasic.Page<SdwanRegion>>({ url: '/api/v1/sdwan/regions', params: toPageQuery(params) })
    .then(toTablePage)
}

export function createSdwanRegion(data: SdwanRegionPayload) {
  return request.post<SdwanRegion>({
    url: '/api/v1/sdwan/regions',
    params: data,
    successMessage: '区域创建成功',
    showSuccessMessage: true
  })
}

export function updateSdwanRegion(id: string, data: SdwanRegionPayload) {
  return request.put<SdwanRegion>({
    url: `/api/v1/sdwan/regions/${id}`,
    params: data,
    successMessage: '区域更新成功',
    showSuccessMessage: true
  })
}

export function deleteSdwanRegion(id: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/regions/${id}`,
    successMessage: '区域删除成功',
    showSuccessMessage: true
  })
}

export interface SdwanControllerPeer extends SdwanBaseEntity {
  regionId: string
  name?: string
  url?: string
  role?: string
  status?: number
  lastSyncAt?: string | null
  lastVersion?: number
  tenantId?: string
}

export interface SdwanControllerPeerPayload {
  regionId: string
  name: string
  url: string
  role: string
  status: number
  syncToken?: string
  remark?: string
}

export function fetchSdwanControllerPeers(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanControllerPeer>> {
  return request
    .get<WebBasic.Page<SdwanControllerPeer>>({
      url: '/api/v1/sdwan/controller-peers',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function createSdwanControllerPeer(data: SdwanControllerPeerPayload) {
  return request.post<SdwanControllerPeer>({
    url: '/api/v1/sdwan/controller-peers',
    params: data,
    successMessage: '控制器对等体创建成功',
    showSuccessMessage: true
  })
}

export function updateSdwanControllerPeer(id: string, data: SdwanControllerPeerPayload) {
  return request.put<SdwanControllerPeer>({
    url: `/api/v1/sdwan/controller-peers/${id}`,
    params: data,
    successMessage: '控制器对等体更新成功',
    showSuccessMessage: true
  })
}

export function deleteSdwanControllerPeer(id: string) {
  return request.del<void>({
    url: `/api/v1/sdwan/controller-peers/${id}`,
    successMessage: '控制器对等体删除成功',
    showSuccessMessage: true
  })
}

export function syncSdwanControllerPeer(id: string, version: number) {
  return request.post<SdwanControllerPeer>({
    url: `/api/v1/sdwan/controller-peers/${id}/sync`,
    params: { version },
    successMessage: '同步版本已记录',
    showSuccessMessage: true
  })
}

export interface SdwanHALeaseView {
  regionId: string
  regionCode?: string
  regionName?: string
  holder?: string
  status?: string
  leader?: boolean
  expiresAt?: string | null
  renewedAt?: string | null
  updatedAt?: string | null
}

export function fetchSdwanHALeases(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanHALeaseView>> {
  return request
    .get<WebBasic.Page<SdwanHALeaseView>>({
      url: '/api/v1/sdwan/ha/leases',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

export function fetchSdwanHALease(regionId: string) {
  return request.get<SdwanHALeaseView>({ url: `/api/v1/sdwan/ha/leases/${regionId}` })
}

export function releaseSdwanHALease(regionId: string) {
  return request.post<SdwanHALeaseView>({
    url: `/api/v1/sdwan/ha/leases/${regionId}/release`,
    successMessage: '区域领导租约已释放',
    showSuccessMessage: true
  })
}

// ---------------------------------------------------------------------------
// 实例业务迁移（指标 48）
// ---------------------------------------------------------------------------

export interface SdwanMigration {
  id: string
  tenantId?: string
  networkId: string
  nodeId: string
  fromNodeId: string
  toNodeId: string
  mode?: string
  status: string
  step?: string
  verify?: string
  startedAt?: string | null
  finishedAt?: string | null
  error?: string
}

export interface SdwanMigrationPayload {
  networkId: string
  nodeId: string
  toNodeId: string
  mode?: string
}

export function fetchSdwanMigrations(networkId?: string) {
  return request.get<SdwanMigration[]>({
    url: '/api/v1/sdwan/migrations',
    params: networkId ? { networkId } : undefined
  })
}

export function createSdwanMigration(data: SdwanMigrationPayload) {
  return postRawJson<SdwanMigration>({
    url: '/api/v1/sdwan/migrations',
    body:
      `{"networkId":${JSON.stringify(data.networkId)},` +
      `"nodeId":${JSON.stringify(data.nodeId)},` +
      `"toNodeId":${JSON.stringify(data.toNodeId)},` +
      `"mode":${JSON.stringify(data.mode || 'manual')}}`,
    successMessage: '迁移任务已创建'
  })
}

export function verifySdwanMigration(id: string) {
  return request.post<SdwanMigration>({
    url: `/api/v1/sdwan/migrations/${id}/verify`,
    successMessage: '接管校验通过'
  })
}

export function rollbackSdwanMigration(id: string) {
  return request.post<SdwanMigration>({
    url: `/api/v1/sdwan/migrations/${id}/rollback`,
    successMessage: '已回切'
  })
}

// ---------------------------------------------------------------------------
// 设备仓储：型号 / 仓库 / 库存 / 出入库流水
// ---------------------------------------------------------------------------

export interface SdwanDeviceModel {
  id: string
  code: string
  name: string
  vendor?: string
  cpu?: string
  memoryGb?: number
  storageGb?: number
  ports?: string
  os?: string
  firmware?: string
  description?: string
  status?: number
}

export interface SdwanDeviceModelPayload {
  code: string
  name: string
  vendor?: string
  cpu?: string
  memoryGb?: number
  storageGb?: number
  ports?: string
  os?: string
  firmware?: string
  description?: string
  status?: number
}

export function fetchSdwanDeviceModels(params?: Record<string, any>) {
  return request.get<SdwanDeviceModel[]>({
    url: '/api/v1/sdwan/inventory/models',
    params
  })
}
export function createSdwanDeviceModel(data: SdwanDeviceModelPayload) {
  return request.post<SdwanDeviceModel>({
    url: '/api/v1/sdwan/inventory/models',
    data,
    successMessage: '型号已创建'
  })
}
export function updateSdwanDeviceModel(id: string, data: SdwanDeviceModelPayload) {
  return request.put<void>({
    url: `/api/v1/sdwan/inventory/models/${id}`,
    data,
    successMessage: '型号已保存'
  })
}
export function deleteSdwanDeviceModel(id: string) {
  return request.del<void>({ url: `/api/v1/sdwan/inventory/models/${id}`, successMessage: '型号已删除' })
}

export interface SdwanWarehouse {
  id: string
  code: string
  name: string
  location?: string
  contact?: string
  phone?: string
  status?: number
}

export interface SdwanProject {
  id: string
  code: string
  name: string
  customer?: string
  owner?: string
  contact?: string
  phone?: string
  location?: string
  description?: string
  status?: number
  startedAt?: string | null
  endedAt?: string | null
  remark?: string
  stat?: {
    total: number
    inStock: number
    reserved: number
    shipped: number
    deployed: number
    returned: number
    scrapped: number
  }
}

export function fetchSdwanProjects(params?: Record<string, any>) {
  return request.get<SdwanProject[]>({ url: '/api/v1/sdwan/projects', params })
}
export function createSdwanProject(data: Partial<SdwanProject>) {
  return request.post<SdwanProject>({
    url: '/api/v1/sdwan/projects',
    data,
    successMessage: '项目已创建'
  })
}
export function updateSdwanProject(id: string, data: Partial<SdwanProject>) {
  return request.put<void>({
    url: `/api/v1/sdwan/projects/${id}`,
    data,
    successMessage: '项目已保存'
  })
}
export function deleteSdwanProject(id: string) {
  return request.del<void>({ url: `/api/v1/sdwan/projects/${id}`, successMessage: '项目已删除' })
}

export function fetchSdwanWarehouses(params?: Record<string, any>) {
  return request.get<SdwanWarehouse[]>({ url: '/api/v1/sdwan/inventory/warehouses', params })
}
export function createSdwanWarehouse(data: Partial<SdwanWarehouse>) {
  return request.post<SdwanWarehouse>({
    url: '/api/v1/sdwan/inventory/warehouses',
    data,
    successMessage: '仓库已创建'
  })
}
export function updateSdwanWarehouse(id: string, data: Partial<SdwanWarehouse>) {
  return request.put<void>({
    url: `/api/v1/sdwan/inventory/warehouses/${id}`,
    data,
    successMessage: '仓库已保存'
  })
}
export function deleteSdwanWarehouse(id: string) {
  return request.del<void>({ url: `/api/v1/sdwan/inventory/warehouses/${id}`, successMessage: '仓库已删除' })
}

export interface SdwanInventoryDevice {
  id: string
  deviceId: string
  sn?: string
  modelId: string
  modelCode?: string
  warehouseId: string
  warehouseCode?: string
  status: string
  project?: string
  projectId?: string
  customer?: string
  batchNo?: string
  purchaseAt?: string | null
  warrantyUntil?: string | null
  nodeId?: string
  agentVersion?: string
  firmware?: string
  lastSeen?: string | null
  remarkInfo?: string
  remark?: string
}

export interface SdwanInventoryDevicePayload {
  deviceId: string
  sn?: string
  modelId: string
  warehouseId: string
  project?: string
  projectId?: string
  customer?: string
  batchNo?: string
  purchaseAt?: string | null
  warrantyUntil?: string | null
  firmware?: string
  remarkInfo?: string
  remark?: string
}

export interface SdwanInventoryActionPayload {
  action: string
  warehouseId?: string
  /** 目标项目 ID（出库/预留必填，来自「项目档案」下拉） */
  projectId?: string
  /** 项目名称（兼容旧调用；传 projectId 时以 ID 为准） */
  project?: string
  customer?: string
  reason?: string
}

export function fetchSdwanInventoryDevices(params: Record<string, any>) {
  return request
    .get<WebBasic.Page<SdwanInventoryDevice>>({
      url: '/api/v1/sdwan/inventory/devices',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}
export function createSdwanInventoryDevice(data: SdwanInventoryDevicePayload) {
  return request.post<SdwanInventoryDevice>({
    url: '/api/v1/sdwan/inventory/devices',
    data,
    successMessage: '设备已入库'
  })
}
export function updateSdwanInventoryDevice(id: string, data: SdwanInventoryDevicePayload) {
  return request.put<void>({
    url: `/api/v1/sdwan/inventory/devices/${id}`,
    data,
    successMessage: '设备信息已保存'
  })
}
export function deleteSdwanInventoryDevice(id: string) {
  return request.del<void>({ url: `/api/v1/sdwan/inventory/devices/${id}`, successMessage: '设备已删除' })
}
export function changeSdwanInventoryStatus(id: string, data: SdwanInventoryActionPayload) {
  return request.post<SdwanInventoryDevice>({
    url: `/api/v1/sdwan/inventory/devices/${id}/action`,
    data,
    successMessage: '库存操作完成'
  })
}

export interface SdwanStockMovement {
  id: string
  inventoryId: string
  deviceId: string
  sn?: string
  kind: string
  fromWarehouseId?: string
  toWarehouseId?: string
  project?: string
  operator?: string
  reason?: string
  occurredAt: string
}

export function fetchSdwanStockMovements(params: Record<string, any>) {
  return request
    .get<WebBasic.Page<SdwanStockMovement>>({
      url: '/api/v1/sdwan/inventory/movements',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}

// ---------------------------------------------------------------------------
// 流量采集（指标 38 / 40）
// ---------------------------------------------------------------------------

export interface SdwanTrafficTask extends SdwanBaseEntity {
  tenantId?: string
  name: string
  networkId: string
  nodeId?: string
  type: string // conntrack | netflow | pcap
  filter?: string
  target?: string
  interval?: number
  status: string // running | stopped | error
  lastRunAt?: string | null
  lastError?: string
}

export interface SdwanTrafficTaskPayload {
  name: string
  networkId: string
  nodeId?: string
  type: string
  filter?: string
  target?: string
  interval?: number
  status?: string
  remark?: string
}

export interface SdwanTrafficRecord extends SdwanBaseLiteEntity {
  tenantId?: string
  taskId?: string
  networkId: string
  nodeId?: string
  src?: string
  dst?: string
  protocol?: string
  srcPort?: number
  dstPort?: number
  bytes?: number
  packets?: number
  app?: string
  startedAt?: string
  endedAt?: string
}

export function fetchSdwanTrafficTasks(params?: Record<string, any>) {
  return request.get<SdwanTrafficTask[]>({ url: '/api/v1/sdwan/traffic/tasks', params })
}
export function createSdwanTrafficTask(data: SdwanTrafficTaskPayload) {
  return request.post<SdwanTrafficTask>({
    url: '/api/v1/sdwan/traffic/tasks',
    data,
    successMessage: '采集任务已创建'
  })
}
export function updateSdwanTrafficTask(id: string, data: SdwanTrafficTaskPayload) {
  return request.put<void>({
    url: `/api/v1/sdwan/traffic/tasks/${id}`,
    data,
    successMessage: '采集任务已保存'
  })
}
export function setSdwanTrafficTaskStatus(id: string, status: string) {
  return request.put<void>({
    url: `/api/v1/sdwan/traffic/tasks/${id}/status`,
    data: { status },
    successMessage: status === 'running' ? '采集任务已开启' : '采集任务已停止'
  })
}
export function deleteSdwanTrafficTask(id: string) {
  return request.del<void>({ url: `/api/v1/sdwan/traffic/tasks/${id}`, successMessage: '采集任务已删除' })
}
export function fetchSdwanTrafficRecords(
  params: Record<string, any>
): Promise<Api.Common.PaginatedResponse<SdwanTrafficRecord>> {
  return request
    .get<WebBasic.Page<SdwanTrafficRecord>>({
      url: '/api/v1/sdwan/traffic/records',
      params: toPageQuery(params)
    })
    .then(toTablePage)
}
export function ingestSdwanTrafficRecords(records: Partial<SdwanTrafficRecord>[]) {
  return request.post<{ accepted: number }>({
    url: '/api/v1/sdwan/traffic/records',
    data: { records },
    successMessage: '流量记录已上报'
  })
}
