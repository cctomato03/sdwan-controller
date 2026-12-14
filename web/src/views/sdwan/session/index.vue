<!-- SDWAN 会话管理 -->
<template>
  <div class="sdwan-session-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader v-model:columns="columnChecks" :loading="loading" @refresh="refreshData">
        <template #left>
          <ElSpace wrap>
            <ElInput v-model="nodeId" placeholder="节点 ID" clearable class="!w-44" @keyup.enter="handleSearch" />
            <ElInput v-model="networkId" placeholder="网络 ID" clearable class="!w-44" @keyup.enter="handleSearch" />
            <ElInput v-model="userId" placeholder="用户 ID" clearable class="!w-44" @keyup.enter="handleSearch" />
            <ElSelect v-model="status" placeholder="全部状态" clearable class="!w-32" @change="handleSearch">
              <ElOption label="在线" value="active" />
              <ElOption label="已过期" value="expired" />
              <ElOption label="已回收" value="reclaimed" />
              <ElOption label="已踢下线" value="kicked" />
            </ElSelect>
            <ElButton type="primary" @click="handleSearch">查询</ElButton>
            <ElButton @click="handleReset">重置</ElButton>
            <ElButton v-auth="'sdwan:session:kick'" :loading="reclaiming" @click="handleReclaim">
              回收过期会话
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

    <!-- 会话详情 -->
    <ElDialog v-model="detailVisible" title="会话详情" width="720px" align-center destroy-on-close>
      <ElDescriptions v-if="detail" :column="2" border>
        <ElDescriptionsItem label="会话 ID">{{ detail.id }}</ElDescriptionsItem>
        <ElDescriptionsItem label="状态">{{ detail.status || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="名称">{{ detail.name || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="用户 ID">{{ detail.userId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="节点 ID">{{ detail.nodeId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="网络 ID">{{ detail.networkId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="子网 ID">{{ detail.subnetId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="虚拟 IP">{{ detail.virtualIp || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="会话密钥">{{ detail.sessionKey || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="存活时长（秒）">{{ detail.survivalSec ?? '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="开始时间">{{ formatTime(detail.startedAt) }}</ElDescriptionsItem>
        <ElDescriptionsItem label="到期时间">{{ formatTime(detail.expiresAt) }}</ElDescriptionsItem>
        <ElDescriptionsItem label="续期时间">{{ formatTime(detail.renewedAt) }}</ElDescriptionsItem>
        <ElDescriptionsItem label="回收时间">{{ formatTime(detail.reclaimedAt) }}</ElDescriptionsItem>
        <ElDescriptionsItem label="隔离校验">
          <ElTag :type="detail.isolationOk ? 'success' : 'danger'" size="small">
            {{ detail.isolationOk ? '通过' : '未通过' }}
          </ElTag>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="创建时间">{{ formatTime(detail.createTime) }}</ElDescriptionsItem>
        <ElDescriptionsItem label="配置" :span="2">
          <span class="break-all">{{ detail.config || '-' }}</span>
        </ElDescriptionsItem>
      </ElDescriptions>
      <template #footer>
        <ElButton @click="detailVisible = false">关闭</ElButton>
      </template>
    </ElDialog>

    <!-- 会话追踪 -->
    <ElDialog v-model="traceVisible" title="会话追踪" width="1100px" align-center destroy-on-close>
      <div class="mb-3 flex flex-wrap items-center gap-3">
        <ElInput v-model="traceForm.msgId" placeholder="消息 ID" clearable class="!w-44" @keyup.enter="searchTrace" />
        <ElInput
          v-model="traceForm.parentMsgId"
          placeholder="父消息 ID"
          clearable
          class="!w-44"
          @keyup.enter="searchTrace"
        />
        <ElInput v-model="traceForm.stage" placeholder="阶段" clearable class="!w-40" @keyup.enter="searchTrace" />
        <ElInput v-model="traceForm.decision" placeholder="决策" clearable class="!w-40" @keyup.enter="searchTrace" />
        <ElButton type="primary" @click="searchTrace">查询</ElButton>
        <ElButton @click="resetTrace">重置</ElButton>
      </div>
      <ArtTable
        :loading="traceLoading"
        :columns="traceColumns"
        :data="traceData"
        :pagination="tracePagination"
        @pagination:size-change="handleTraceSizeChange"
        @pagination:current-change="handleTraceCurrentChange"
      />
      <template #footer>
        <ElButton @click="traceVisible = false">关闭</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import ArtButtonMore from '@/components/core/forms/art-button-more/index.vue'
  import type { ButtonMoreItem } from '@/components/core/forms/art-button-more/index.vue'
  import { useTable } from '@/hooks/core/useTable'
  import { useTableColumns } from '@/hooks/core/useTableColumns'
  import {
    fetchSdwanSessions,
    fetchSdwanSession,
    kickSdwanSession,
    fetchSdwanSessionTrace,
    reclaimSdwanSessions,
    type SdwanSession,
    type SdwanTrace
  } from '@/api/sdwan'
  import { ElTag, ElMessageBox } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanSession' })

  const nodeId = ref('')
  const networkId = ref('')
  const userId = ref('')
  const status = ref<string | undefined>(undefined)
  const reclaiming = ref(false)

  const statusText: Record<string, string> = {
    active: '在线',
    expired: '已过期',
    reclaimed: '已回收',
    kicked: '已踢下线'
  }

  const statusTag: Record<string, string> = {
    active: 'success',
    expired: 'warning',
    reclaimed: 'info',
    kicked: 'danger'
  }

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
    refreshData
  } = useTable({
    core: {
      apiFn: fetchSdwanSessions,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '会话名称', minWidth: 140 },
        { prop: 'userId', label: '用户 ID', minWidth: 140 },
        { prop: 'nodeId', label: '节点 ID', minWidth: 150 },
        { prop: 'networkId', label: '网络 ID', minWidth: 150 },
        { prop: 'virtualIp', label: '虚拟 IP', minWidth: 120 },
        { prop: 'survivalSec', label: '存活（秒）', width: 100 },
        {
          prop: 'status',
          label: '状态',
          width: 110,
          formatter: (row: SdwanSession) =>
            h(
              ElTag,
              { type: (statusTag[row.status || ''] || 'info') as any, size: 'small' },
              () => statusText[row.status || ''] || row.status || '-'
            )
        },
        {
          prop: 'startedAt',
          label: '开始时间',
          width: 170,
          formatter: (row: SdwanSession) => formatTime(row.startedAt)
        },
        {
          prop: 'expiresAt',
          label: '到期时间',
          width: 170,
          formatter: (row: SdwanSession) => formatTime(row.expiresAt)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanSession) =>
            h(ArtButtonMore, {
              list: [
                { key: 'detail', label: '查看详情', icon: 'ri:eye-line', auth: 'sdwan:session:list' },
                { key: 'trace', label: '会话追踪', icon: 'ri:route-line', auth: 'sdwan:session:trace' },
                {
                  key: 'kick',
                  label: '强制下线',
                  icon: 'ri:logout-box-r-line',
                  color: '#f56c6c',
                  auth: 'sdwan:session:kick',
                  disabled: row.status !== 'active'
                }
              ],
              onClick: (item: ButtonMoreItem) => {
                if (item.key === 'detail') openDetail(row)
                else if (item.key === 'trace') openTrace(row)
                else handleKick(row)
              }
            })
        }
      ]
    }
  })

  const handleSearch = () => {
    replaceSearchParams({
      nodeId: nodeId.value || undefined,
      networkId: networkId.value || undefined,
      userId: userId.value || undefined,
      status: status.value
    })
    getData()
  }

  const handleReset = () => {
    nodeId.value = ''
    networkId.value = ''
    userId.value = ''
    status.value = undefined
    resetSearchParams()
    getData()
  }

  // 详情
  const detailVisible = ref(false)
  const detail = ref<SdwanSession | null>(null)
  const openDetail = async (row: SdwanSession) => {
    detail.value = await fetchSdwanSession(row.id)
    detailVisible.value = true
  }

  // 踢下线
  const handleKick = async (row: SdwanSession) => {
    try {
      await ElMessageBox.confirm(`确定强制将会话「${row.name || row.id}」下线吗？`, '下线确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await kickSdwanSession(row.id)
    refreshData()
  }

  // 回收
  const handleReclaim = async () => {
    try {
      await ElMessageBox.confirm('确定回收所有已过期的会话吗？', '回收确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    reclaiming.value = true
    try {
      await reclaimSdwanSessions()
      refreshData()
    } finally {
      reclaiming.value = false
    }
  }

  // 追踪
  const traceVisible = ref(false)
  const traceLoading = ref(false)
  const traceSessionId = ref('')
  const traceForm = reactive({ msgId: '', parentMsgId: '', stage: '', decision: '' })
  const tracePagination = reactive({ current: 1, size: 10, total: 0 })
  const traceData = ref<SdwanTrace[]>([])

  const { columns: traceColumns } = useTableColumns<SdwanTrace>(() => [
    { type: 'index', width: 60, label: '序号' },
    { prop: 'seq', label: '序号值', width: 90 },
    { prop: 'traceId', label: '追踪 ID', minWidth: 160 },
    { prop: 'msgId', label: '消息 ID', minWidth: 160 },
    { prop: 'parentMsgId', label: '父消息 ID', minWidth: 160 },
    { prop: 'stage', label: '阶段', width: 110 },
    { prop: 'decision', label: '决策', width: 110 },
    { prop: 'nodeId', label: '节点 ID', minWidth: 150 },
    { prop: 'networkId', label: '网络 ID', minWidth: 150 },
    { prop: 'hash', label: '哈希', minWidth: 200, showOverflowTooltip: true },
    {
      prop: 'occurredAt',
      label: '发生时间',
      width: 170,
      formatter: (row: SdwanTrace) => formatTime(row.occurredAt)
    }
  ])

  const loadTrace = async () => {
    if (!traceSessionId.value) return
    traceLoading.value = true
    try {
      const res = await fetchSdwanSessionTrace(traceSessionId.value, {
        current: tracePagination.current,
        size: tracePagination.size,
        msgId: traceForm.msgId || undefined,
        parentMsgId: traceForm.parentMsgId || undefined,
        stage: traceForm.stage || undefined,
        decision: traceForm.decision || undefined
      })
      traceData.value = res.records
      tracePagination.total = res.total
      tracePagination.current = res.current
      tracePagination.size = res.size
    } finally {
      traceLoading.value = false
    }
  }

  const openTrace = (row: SdwanSession) => {
    traceSessionId.value = row.id
    Object.assign(traceForm, { msgId: '', parentMsgId: '', stage: '', decision: '' })
    tracePagination.current = 1
    traceVisible.value = true
    loadTrace()
  }

  const searchTrace = () => {
    tracePagination.current = 1
    loadTrace()
  }

  const resetTrace = () => {
    Object.assign(traceForm, { msgId: '', parentMsgId: '', stage: '', decision: '' })
    tracePagination.current = 1
    loadTrace()
  }

  const handleTraceSizeChange = (size: number) => {
    tracePagination.size = size
    tracePagination.current = 1
    loadTrace()
  }

  const handleTraceCurrentChange = (page: number) => {
    tracePagination.current = page
    loadTrace()
  }
</script>

<style scoped>
  .break-all {
    word-break: break-all;
  }
</style>
