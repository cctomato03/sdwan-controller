<!-- SDWAN 节点管理：节点台账 / 入网令牌 -->
<template>
  <div class="sdwan-node-page art-full-height">
    <ElTabs v-model="activeTab" class="sdwan-tabs">
      <ElTabPane label="节点列表" name="nodes">
        <ElCard class="art-table-card">
          <ArtTableHeader v-model:columns="columnChecks" :loading="loading" @refresh="refreshData">
            <template #left>
              <ElSpace wrap>
                <ElInput
                  v-model="keyword"
                  placeholder="搜索名称 / SN / 主机名"
                  clearable
                  class="!w-56"
                  @keyup.enter="handleSearch"
                  @clear="handleSearch"
                />
                <ElSelect
                  v-model="status"
                  placeholder="全部状态"
                  clearable
                  class="!w-32"
                  @change="handleSearch"
                >
                  <ElOption label="待审批" value="pending" />
                  <ElOption label="在线" value="online" />
                  <ElOption label="离线" value="offline" />
                  <ElOption label="已阻断" value="blocked" />
                  <ElOption label="已吊销" value="revoked" />
                </ElSelect>
                <ElButton type="primary" @click="handleSearch">查询</ElButton>
                <ElButton @click="handleReset">重置</ElButton>
                <ElButton v-auth="'sdwan:node:create'" @click="openNodeDialog('add', null)" v-ripple>
                  新增节点
                </ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>

          <ArtTable
            :loading="loading"
            :columns="columns"
            :data="data"
            :pagination="pagination"
            @pagination:size-change="handleSizeChange"
            @pagination:current-change="handleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <ElTabPane label="入网令牌" name="tokens">
        <ElCard class="art-table-card">
          <ArtTableHeader
            v-model:columns="tokenColumnChecks"
            :loading="tokenLoading"
            @refresh="tokenRefreshData"
          >
            <template #left>
              <ElSpace wrap>
                <ElButton
                  v-auth="'sdwan:token:create'"
                  type="primary"
                  @click="openTokenDialog"
                  v-ripple
                >
                  签发入网令牌
                </ElButton>
                <span class="text-sm text-g-500">令牌明文仅在签发时展示一次</span>
              </ElSpace>
            </template>
          </ArtTableHeader>

          <ArtTable
            :loading="tokenLoading"
            :columns="tokenColumns"
            :data="tokenData"
            :pagination="tokenPagination"
            @pagination:size-change="tokenHandleSizeChange"
            @pagination:current-change="tokenHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>
    </ElTabs>

    <!-- 节点新增 / 编辑 -->
    <ElDialog
      v-model="nodeDialogVisible"
      :title="nodeDialogType === 'add' ? '新增节点' : '编辑节点'"
      width="760px"
      align-center
      destroy-on-close
    >
      <ElForm ref="nodeFormRef" :model="nodeForm" :rules="nodeRules" label-width="100px">
        <ElRow :gutter="16">
          <ElCol :span="12">
            <ElFormItem label="节点名称" prop="name">
              <ElInput v-model.trim="nodeForm.name" placeholder="如：杭州-边缘-01" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="序列号" prop="sn">
              <ElInput v-model.trim="nodeForm.sn" placeholder="设备唯一序列号" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="主机名">
              <ElInput v-model.trim="nodeForm.hostname" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="架构">
              <ElSelect v-model="nodeForm.arch" class="w-full">
                <ElOption label="x86_64" value="x86_64" />
                <ElOption label="arm64" value="arm64" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="操作系统">
              <ElInput v-model.trim="nodeForm.os" placeholder="如：Ubuntu 22.04" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="设备类型">
              <ElInput v-model.trim="nodeForm.deviceType" placeholder="如：edge / gateway" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="区域 ID">
              <ElInput v-model.trim="nodeForm.regionId" placeholder="留空为 0" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="站点">
              <ElInput v-model.trim="nodeForm.site" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="位置">
              <ElInput v-model.trim="nodeForm.location" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="公网 IP">
              <ElInput v-model.trim="nodeForm.publicIp" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="管理 IP">
              <ElInput v-model.trim="nodeForm.mgmtIp" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="状态">
              <ElSelect v-model="nodeForm.status" class="w-full">
                <ElOption label="待审批" value="pending" />
                <ElOption label="在线" value="online" />
                <ElOption label="离线" value="offline" />
                <ElOption label="已阻断" value="blocked" />
                <ElOption label="已吊销" value="revoked" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="标签">
              <ElInput v-model="nodeForm.tags" placeholder="JSON 数组文本，如 [&quot;edge&quot;]" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="ABAC 属性">
              <ElInput v-model="nodeForm.attributes" type="textarea" :rows="2" placeholder="JSON 文本" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="备注">
              <ElInput v-model="nodeForm.remark" type="textarea" :rows="2" maxlength="200" />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
      <template #footer>
        <ElButton @click="nodeDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="nodeSubmitting" @click="submitNode">提交</ElButton>
      </template>
    </ElDialog>

    <!-- 审批节点 -->
    <ElDialog v-model="approveVisible" title="审批节点入网" width="560px" align-center destroy-on-close>
      <ElForm ref="approveFormRef" :model="approveForm" label-width="100px">
        <ElFormItem label="节点">
          <span>{{ actionNode?.name }}（{{ actionNode?.sn }}）</span>
        </ElFormItem>
        <ElFormItem label="加入网络" prop="networkIds">
          <ElSelect v-model="approveForm.networkIds" multiple filterable class="w-full" placeholder="选择要加入的虚拟网络">
            <ElOption
              v-for="item in networks"
              :key="item.id"
              :label="`${item.name}（${item.code}）`"
              :value="item.id"
            />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="节点角色">
          <ElSelect v-model="approveForm.role" class="w-full">
            <ElOption label="成员" value="member" />
            <ElOption label="中继" value="relay" />
            <ElOption label="灯塔" value="lighthouse" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="证书有效期">
          <ElInputNumber v-model="approveForm.lifetimeDays" :min="1" :max="3650" />
          <span class="ml-2 text-sm text-g-500">天</span>
        </ElFormItem>
        <ElFormItem label="备注">
          <ElInput v-model="approveForm.remark" type="textarea" :rows="2" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="approveVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="actionLoading" @click="submitApprove">确认审批</ElButton>
      </template>
    </ElDialog>

    <!-- 阻断节点 -->
    <ElDialog v-model="blockVisible" title="阻断节点" width="480px" align-center destroy-on-close>
      <ElForm label-width="80px">
        <ElFormItem label="节点">
          <span>{{ actionNode?.name }}</span>
        </ElFormItem>
        <ElFormItem label="原因">
          <ElInput v-model="blockReason" type="textarea" :rows="3" maxlength="255" placeholder="请输入阻断原因" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="blockVisible = false">取消</ElButton>
        <ElButton type="danger" :loading="actionLoading" @click="submitBlock">确认阻断</ElButton>
      </template>
    </ElDialog>

    <!-- 证书续期 -->
    <ElDialog v-model="renewVisible" title="节点证书续期" width="520px" align-center destroy-on-close>
      <ElForm ref="renewFormRef" :model="renewForm" label-width="100px">
        <ElFormItem label="节点">
          <span>{{ actionNode?.name }}</span>
        </ElFormItem>
        <ElFormItem label="网络" prop="networkId">
          <ElSelect v-model="renewForm.networkId" filterable class="w-full" placeholder="选择网络">
            <ElOption
              v-for="item in networks"
              :key="item.id"
              :label="`${item.name}（${item.code}）`"
              :value="item.id"
            />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="有效期">
          <ElInputNumber v-model="renewForm.lifetimeDays" :min="1" :max="3650" />
          <span class="ml-2 text-sm text-g-500">天</span>
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="renewVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="actionLoading" @click="submitRenew">确认续期</ElButton>
      </template>
    </ElDialog>

    <!-- Agent 令牌轮换 -->
    <ElDialog v-model="agentTokenVisible" title="轮换 Agent 令牌" width="520px" align-center destroy-on-close>
      <ElForm label-width="100px">
        <ElFormItem label="节点">
          <span>{{ actionNode?.name }}</span>
        </ElFormItem>
        <ElFormItem label="令牌名称">
          <ElInput v-model="agentTokenForm.name" placeholder="可选，默认按节点生成" />
        </ElFormItem>
        <ElFormItem label="有效期">
          <ElInputNumber v-model="agentTokenForm.expiresInDays" :min="1" :max="3650" />
          <span class="ml-2 text-sm text-g-500">天</span>
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="agentTokenVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="actionLoading" @click="submitAgentToken">生成令牌</ElButton>
      </template>
    </ElDialog>

    <!-- 令牌明文展示 -->
    <ElDialog v-model="issuedVisible" :title="issuedTitle" width="560px" align-center>
      <ElAlert
        title="请立即复制并妥善保存，关闭后无法再次查看明文。"
        type="warning"
        :closable="false"
        show-icon
        class="mb-3"
      />
      <ElInput v-model="issuedToken" readonly type="textarea" :rows="3" />
      <template #footer>
        <ElButton @click="copyIssuedToken">复制令牌</ElButton>
        <ElButton type="primary" @click="issuedVisible = false">我已保存</ElButton>
      </template>
    </ElDialog>

    <!-- 签发入网令牌 -->
    <ElDialog v-model="tokenDialogVisible" title="签发入网令牌" width="600px" align-center destroy-on-close>
      <ElForm ref="tokenFormRef" :model="tokenForm" :rules="tokenRules" label-width="100px">
        <ElFormItem label="令牌名称" prop="name">
          <ElInput v-model.trim="tokenForm.name" placeholder="如：杭州机房批量入网" />
        </ElFormItem>
        <ElFormItem label="节点提示">
          <ElInput v-model.trim="tokenForm.nodeHint" placeholder="可选，便于识别目标节点" />
        </ElFormItem>
        <ElFormItem label="加入网络" prop="networkIds">
          <ElSelect v-model="tokenForm.networkIds" multiple filterable class="w-full">
            <ElOption
              v-for="item in networks"
              :key="item.id"
              :label="`${item.name}（${item.code}）`"
              :value="item.id"
            />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="节点角色">
          <ElSelect v-model="tokenForm.role" class="w-full">
            <ElOption label="成员" value="member" />
            <ElOption label="中继" value="relay" />
            <ElOption label="灯塔" value="lighthouse" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="最大使用次数">
          <ElInputNumber v-model="tokenForm.maxUses" :min="0" :max="10000" />
        </ElFormItem>
        <ElFormItem label="有效期">
          <ElInputNumber v-model="tokenForm.expiresInHours" :min="1" :max="8760" />
          <span class="ml-2 text-sm text-g-500">小时</span>
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="tokenDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="actionLoading" @click="submitToken">签发</ElButton>
      </template>
    </ElDialog>

    <!-- 强制中继路径（指标 18） -->
    <ElDialog v-model="forcedRelayVisible" title="强制中继路径" width="520px" align-center destroy-on-close>
      <ElAlert
        title="填写后，该节点在此虚拟网络中的流量只经指定中继转发；留空或填 0 表示取消强制、使用全部可用中继。"
        type="info"
        :closable="false"
        show-icon
        class="mb-3"
      />
      <ElForm label-width="110px">
        <ElFormItem label="节点">
          <span>{{ actionNode?.name }}</span>
        </ElFormItem>
        <ElFormItem label="网络 ID" required>
          <ElInput v-model.trim="forcedRelayForm.networkId" placeholder="如 2131952097141198848" />
        </ElFormItem>
        <ElFormItem label="中继节点 ID">
          <ElInput v-model.trim="forcedRelayForm.relayNodeId" placeholder="留空 / 0 表示取消强制" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="forcedRelayVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="actionLoading" @click="submitForcedRelay">保存</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import ArtButtonMore from '@/components/core/forms/art-button-more/index.vue'
  import type { ButtonMoreItem } from '@/components/core/forms/art-button-more/index.vue'
  import { useTable } from '@/hooks/core/useTable'
  import {
    fetchSdwanNodes,
    createSdwanNode,
    updateSdwanNode,
    deleteSdwanNode,
    approveSdwanNode,
    blockSdwanNode,
    renewSdwanNodeCert,
    revokeSdwanNode,
    rotateSdwanNodeAgentToken,
    rearmSdwanNodeClaim,
    setSdwanForcedRelay,
    fetchSdwanNetworks,
    fetchSdwanEnrollmentTokens,
    createSdwanEnrollmentToken,
    deleteSdwanEnrollmentToken,
    type SdwanNode,
    type SdwanNetwork,
    type SdwanEnrollmentToken
  } from '@/api/sdwan'
  import { ElTag, ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanNode' })

  const activeTab = ref('nodes')
  const keyword = ref('')
  const status = ref<string | undefined>(undefined)

  const networks = ref<SdwanNetwork[]>([])
  const actionNode = ref<SdwanNode | null>(null)
  const actionLoading = ref(false)

  const statusText: Record<string, string> = {
    pending: '待审批',
    online: '在线',
    offline: '离线',
    blocked: '已阻断',
    revoked: '已吊销'
  }
  const statusTag: Record<string, string> = {
    pending: 'warning',
    online: 'success',
    offline: 'info',
    blocked: 'danger',
    revoked: 'danger'
  }

  // ---------------- 节点列表 ----------------
  const {
    columns,
    columnChecks,
    data,
    loading,
    pagination,
    getData,
    replaceSearchParams,
    resetSearchParams,
    handleSizeChange,
    handleCurrentChange,
    refreshData,
    refreshCreate,
    refreshUpdate,
    refreshRemove
  } = useTable({
    core: {
      apiFn: fetchSdwanNodes,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '节点名称', minWidth: 150 },
        { prop: 'sn', label: '序列号', minWidth: 150, showOverflowTooltip: true },
        { prop: 'deviceId', label: '设备唯一标识', minWidth: 230, visible: false, showOverflowTooltip: true },
        { prop: 'hostname', label: '主机名', minWidth: 120 },
        {
          prop: 'status',
          label: '状态',
          width: 100,
          formatter: (row: SdwanNode) =>
            h(
              ElTag,
              { type: (statusTag[row.status || ''] || 'info') as any, size: 'small' },
              () => statusText[row.status || ''] || row.status || '-'
            )
        },
        { prop: 'arch', label: '架构', width: 90, visible: false },
        { prop: 'os', label: '操作系统', minWidth: 130, visible: false },
        { prop: 'site', label: '站点', minWidth: 110 },
        { prop: 'publicIp', label: '公网 IP', minWidth: 130 },
        {
          prop: 'health',
          label: '健康度',
          width: 90,
          formatter: (row: SdwanNode) => `${row.health ?? 0}%`
        },
        { prop: 'agentVersion', label: 'Agent 版本', width: 110, visible: false },
        {
          prop: 'lastSeen',
          label: '最后心跳',
          width: 170,
          formatter: (row: SdwanNode) => formatTime(row.lastSeen)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanNode) =>
            h(ArtButtonMore, {
              list: [
                {
                  key: 'edit',
                  label: '编辑节点',
                  icon: 'ri:edit-2-line',
                  auth: 'sdwan:node:update'
                },
                {
                  key: 'approve',
                  label: '审批入网',
                  icon: 'ri:shield-check-line',
                  auth: 'sdwan:node:approve',
                  disabled: row.status !== 'pending'
                },
                {
                  key: 'renew',
                  label: '证书续期',
                  icon: 'ri:refresh-line',
                  auth: 'sdwan:cert:renew'
                },
                {
                  key: 'block',
                  label: '阻断节点',
                  icon: 'ri:forbid-2-line',
                  auth: 'sdwan:node:block'
                },
                {
                  key: 'revoke',
                  label: '吊销节点',
                  icon: 'ri:close-circle-line',
                  color: '#f56c6c',
                  auth: 'sdwan:cert:revoke'
                },
                {
                  key: 'agentToken',
                  label: '轮换 Agent 令牌',
                  icon: 'ri:key-2-line',
                  auth: 'sdwan:node:update'
                },
                {
                  key: 'claimRearm',
                  label: '重发入网领取',
                  icon: 'ri:send-plane-line',
                  auth: 'sdwan:node:update'
                },
                {
                  key: 'forcedRelay',
                  label: '强制中继路径',
                  icon: 'ri:route-line',
                  auth: 'sdwan:node:update'
                },
                {
                  key: 'delete',
                  label: '删除节点',
                  icon: 'ri:delete-bin-4-line',
                  color: '#f56c6c',
                  auth: 'sdwan:node:delete'
                }
              ],
              onClick: (item: ButtonMoreItem) => handleNodeAction(item.key as string, row)
            })
        }
      ]
    }
  })

  const handleSearch = () => {
    replaceSearchParams({ keyword: keyword.value || undefined, status: status.value })
    getData()
  }

  const handleReset = () => {
    keyword.value = ''
    status.value = undefined
    resetSearchParams()
    getData()
  }

  // ---------------- 节点表单 ----------------
  const nodeDialogVisible = ref(false)
  const nodeDialogType = ref<'add' | 'edit'>('add')
  const editingNodeId = ref<string | null>(null)
  const nodeSubmitting = ref(false)
  const nodeFormRef = ref<FormInstance>()

  const nodeForm = reactive({
    name: '',
    sn: '',
    hostname: '',
    arch: 'x86_64',
    os: '',
    deviceType: '',
    regionId: '',
    site: '',
    location: '',
    publicIp: '',
    mgmtIp: '',
    tags: '',
    attributes: '',
    remarkInfo: '',
    status: 'pending',
    remark: ''
  })

  const nodeRules: FormRules = {
    name: [{ required: true, message: '请输入节点名称', trigger: 'blur' }],
    sn: [{ required: true, message: '请输入序列号', trigger: 'blur' }]
  }

  const openNodeDialog = (type: 'add' | 'edit', row: SdwanNode | null) => {
    nodeDialogType.value = type
    editingNodeId.value = row?.id ?? null
    nodeFormRef.value?.clearValidate()
    Object.assign(nodeForm, {
      name: row?.name ?? '',
      sn: row?.sn ?? '',
      hostname: row?.hostname ?? '',
      arch: row?.arch ?? 'x86_64',
      os: row?.os ?? '',
      deviceType: row?.deviceType ?? '',
      regionId: row?.regionId ?? '',
      site: row?.site ?? '',
      location: row?.location ?? '',
      publicIp: row?.publicIp ?? '',
      mgmtIp: row?.mgmtIp ?? '',
      tags: row?.tags ?? '',
      attributes: row?.attributes ?? '',
      remarkInfo: row?.remarkInfo ?? '',
      status: row?.status ?? 'pending',
      remark: row?.remark ?? ''
    })
    nodeDialogVisible.value = true
  }

  const submitNode = async () => {
    if (!nodeFormRef.value) return
    const valid = await nodeFormRef.value.validate().catch(() => false)
    if (!valid) return
    nodeSubmitting.value = true
    try {
      const payload = { ...nodeForm, regionId: nodeForm.regionId || '0' }
      if (nodeDialogType.value === 'add') {
        await createSdwanNode(payload)
        refreshCreate()
      } else if (editingNodeId.value) {
        await updateSdwanNode(editingNodeId.value, payload)
        refreshUpdate()
      }
      nodeDialogVisible.value = false
    } finally {
      nodeSubmitting.value = false
    }
  }

  // 强制中继（指标 18）
  const submitForcedRelay = async () => {
    if (!actionNode.value || !forcedRelayForm.networkId) {
      ElMessage.warning('请填写虚拟网络 ID')
      return
    }
    actionLoading.value = true
    try {
      await setSdwanForcedRelay(actionNode.value.id, forcedRelayForm.networkId, forcedRelayForm.relayNodeId)
      forcedRelayVisible.value = false
    } finally {
      actionLoading.value = false
    }
  }

  // ---------------- 节点操作 ----------------
  const handleNodeAction = (key: string, row: SdwanNode) => {
    actionNode.value = row
    if (key === 'edit') {
      openNodeDialog('edit', row)
    } else if (key === 'approve') {
      openApprove(row)
    } else if (key === 'block') {
      blockReason.value = ''
      blockVisible.value = true
    } else if (key === 'renew') {
      openRenew(row)
    } else if (key === 'revoke') {
      confirmRevoke(row)
    } else if (key === 'agentToken') {
      agentTokenForm.name = `${row.name}-agent-token`
      agentTokenForm.expiresInDays = 365
      agentTokenVisible.value = true
    } else if (key === 'claimRearm') {
      confirmClaimRearm(row)
    } else if (key === 'forcedRelay') {
      forcedRelayForm.networkId = ''
      forcedRelayForm.relayNodeId = ''
      forcedRelayVisible.value = true
    } else if (key === 'delete') {
      confirmDeleteNode(row)
    }
  }

  // 审批
  const approveVisible = ref(false)
  const approveFormRef = ref<FormInstance>()
  const approveForm = reactive({
    networkIds: [] as string[],
    role: 'member',
    lifetimeDays: 365,
    remark: ''
  })

  const openApprove = (row: SdwanNode) => {
    actionNode.value = row
    approveForm.networkIds = []
    approveForm.role = 'member'
    approveForm.lifetimeDays = 365
    approveForm.remark = ''
    approveVisible.value = true
  }

  const submitApprove = async () => {
    if (!actionNode.value) return
    if (approveForm.networkIds.length === 0) {
      ElMessage.warning('请至少选择一个虚拟网络')
      return
    }
    actionLoading.value = true
    try {
      const result = await approveSdwanNode(actionNode.value.id, {
        networkIds: approveForm.networkIds,
        role: approveForm.role,
        lifetimeDays: approveForm.lifetimeDays,
        remark: approveForm.remark
      })
      approveVisible.value = false
      refreshData()
      const credentials = result?.credentials || []
      ElMessageBox.alert(
        `节点已审批，共签发 ${credentials.length} 份网络凭据${
          result?.mgmt ? '，并已签发管理证书' : ''
        }。`,
        '审批完成',
        { confirmButtonText: '知道了', type: 'success' }
      ).catch(() => null)
    } finally {
      actionLoading.value = false
    }
  }

  // 阻断
  const blockVisible = ref(false)
  const blockReason = ref('')

  const submitBlock = async () => {
    if (!actionNode.value) return
    if (!blockReason.value.trim()) {
      ElMessage.warning('请输入阻断原因')
      return
    }
    actionLoading.value = true
    try {
      await blockSdwanNode(actionNode.value.id, blockReason.value.trim())
      blockVisible.value = false
      refreshData()
    } finally {
      actionLoading.value = false
    }
  }

  // 续期
  const renewVisible = ref(false)
  const renewFormRef = ref<FormInstance>()
  const renewForm = reactive({ networkId: '', lifetimeDays: 365 })

  const openRenew = (row: SdwanNode) => {
    actionNode.value = row
    renewForm.networkId = networks.value[0]?.id || ''
    renewForm.lifetimeDays = 365
    renewVisible.value = true
  }

  const submitRenew = async () => {
    if (!actionNode.value) return
    actionLoading.value = true
    try {
      const credential = await renewSdwanNodeCert(actionNode.value.id, {
        networkId: renewForm.networkId || '0',
        lifetimeDays: renewForm.lifetimeDays
      })
      renewVisible.value = false
      refreshData()
      ElMessageBox.alert(
        `证书续期成功。序列号：${credential?.serial || '-'}，虚拟 IP：${credential?.virtualIp || '-'}。`,
        '续期完成',
        { confirmButtonText: '知道了', type: 'success' }
      ).catch(() => null)
    } finally {
      actionLoading.value = false
    }
  }

  // 吊销
  const confirmRevoke = async (row: SdwanNode) => {
    try {
      await ElMessageBox.confirm(`确定吊销节点「${row.name}」的证书与接入资格吗？`, '吊销确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await revokeSdwanNode(row.id)
    refreshData()
  }

  // Agent 令牌
  const forcedRelayVisible = ref(false)
  const forcedRelayForm = reactive({ networkId: '', relayNodeId: '' })
  const agentTokenVisible = ref(false)
  const agentTokenForm = reactive({ name: '', expiresInDays: 365 })

  const issuedVisible = ref(false)
  const issuedTitle = ref('令牌明文')
  const issuedToken = ref('')

  const showIssued = (title: string, token: string) => {
    issuedTitle.value = title
    issuedToken.value = token
    issuedVisible.value = true
  }

  const copyIssuedToken = async () => {
    try {
      await navigator.clipboard.writeText(issuedToken.value)
      ElMessage.success('已复制到剪贴板')
    } catch {
      ElMessage.warning('复制失败，请手动选择文本复制')
    }
  }

  const submitAgentToken = async () => {
    if (!actionNode.value) return
    actionLoading.value = true
    try {
      const result = await rotateSdwanNodeAgentToken(actionNode.value.id, {
        name: agentTokenForm.name || undefined,
        expiresInDays: agentTokenForm.expiresInDays
      })
      agentTokenVisible.value = false
      showIssued('Agent 令牌已轮换', result.plainToken)
    } finally {
      actionLoading.value = false
    }
  }

  // 重新领取
  const confirmClaimRearm = async (row: SdwanNode) => {
    try {
      await ElMessageBox.confirm(
        `确定为节点「${row.name}」重新发放入网领取机会吗？旧领取状态将被重置。`,
        '重新领取确认',
        { confirmButtonText: '确定', cancelButtonText: '取消', type: 'warning' }
      )
    } catch {
      return
    }
    const result = await rearmSdwanNodeClaim(row.id)
    refreshData()
    if (result?.enrollmentToken?.plainToken) {
      showIssued('新的入网令牌', result.enrollmentToken.plainToken)
    } else {
      ElMessage.success('入网领取机会已重新发放')
    }
  }

  // 删除
  const confirmDeleteNode = async (row: SdwanNode) => {
    try {
      await ElMessageBox.confirm(`确定删除节点「${row.name}」吗？`, '删除确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanNode(row.id)
    refreshRemove()
  }

  // ---------------- 入网令牌 ----------------
  const tokenDialogVisible = ref(false)
  const tokenFormRef = ref<FormInstance>()
  const tokenForm = reactive({
    name: '',
    nodeHint: '',
    networkIds: [] as string[],
    role: 'member',
    maxUses: 1,
    expiresInHours: 24
  })

  const tokenRules: FormRules = {
    name: [{ required: true, message: '请输入令牌名称', trigger: 'blur' }],
    networkIds: [{ required: true, message: '请至少选择一个网络', trigger: 'change' }]
  }

  const {
    columns: tokenColumns,
    columnChecks: tokenColumnChecks,
    data: tokenData,
    loading: tokenLoading,
    pagination: tokenPagination,
    handleSizeChange: tokenHandleSizeChange,
    handleCurrentChange: tokenHandleCurrentChange,
    refreshData: tokenRefreshData
  } = useTable({
    core: {
      apiFn: fetchSdwanEnrollmentTokens,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '令牌名称', minWidth: 150 },
        { prop: 'tokenHint', label: '令牌提示', minWidth: 150 },
        { prop: 'nodeHint', label: '节点提示', minWidth: 150 },
        { prop: 'role', label: '角色', width: 100 },
        {
          prop: 'usage',
          label: '使用情况',
          width: 110,
          formatter: (row: SdwanEnrollmentToken) => `${row.usedCount ?? 0} / ${row.maxUses ?? 0}`
        },
        {
          prop: 'status',
          label: '状态',
          width: 100,
          formatter: (row: SdwanEnrollmentToken) =>
            h(
              ElTag,
              { type: row.status === 'active' ? 'success' : 'info', size: 'small' },
              () => tokenStatusText[row.status || ''] || row.status || '-'
            )
        },
        {
          prop: 'expiresAt',
          label: '过期时间',
          width: 170,
          formatter: (row: SdwanEnrollmentToken) => formatTime(row.expiresAt)
        },
        {
          prop: 'createTime',
          label: '创建时间',
          width: 170,
          formatter: (row: SdwanEnrollmentToken) => formatTime(row.createTime)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanEnrollmentToken) =>
            h(ArtButtonMore, {
              list: [
                {
                  key: 'delete',
                  label: '吊销令牌',
                  icon: 'ri:delete-bin-4-line',
                  color: '#f56c6c',
                  auth: 'sdwan:token:delete'
                }
              ],
              onClick: () => confirmDeleteToken(row)
            })
        }
      ]
    }
  })

  const tokenStatusText: Record<string, string> = {
    active: '有效',
    expired: '已过期',
    revoked: '已吊销',
    exhausted: '已用尽'
  }

  const openTokenDialog = () => {
    tokenFormRef.value?.clearValidate()
    Object.assign(tokenForm, {
      name: '',
      nodeHint: '',
      networkIds: [],
      role: 'member',
      maxUses: 1,
      expiresInHours: 24
    })
    tokenDialogVisible.value = true
  }

  const submitToken = async () => {
    if (!tokenFormRef.value) return
    const valid = await tokenFormRef.value.validate().catch(() => false)
    if (!valid) return
    actionLoading.value = true
    try {
      const result = await createSdwanEnrollmentToken({ ...tokenForm })
      tokenDialogVisible.value = false
      tokenRefreshData()
      showIssued('入网令牌已签发', result.plainToken)
    } finally {
      actionLoading.value = false
    }
  }

  const confirmDeleteToken = async (row: SdwanEnrollmentToken) => {
    try {
      await ElMessageBox.confirm(`确定吊销入网令牌「${row.name || row.tokenHint}」吗？`, '吊销确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanEnrollmentToken(row.id)
    tokenRefreshData()
  }

  onMounted(async () => {
    const res = await fetchSdwanNetworks({ current: 1, size: 200 })
    networks.value = res.records
  })
</script>
