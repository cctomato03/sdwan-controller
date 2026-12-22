<!-- SDWAN 流量采集（指标 38/40）：按虚拟网络维度配置 conntrack/netflow/pcap 采集任务，查看采集结果 -->
<template>
  <div class="sdwan-traffic-page art-full-height">
    <ElAlert
      class="mb-3"
      type="warning"
      :closable="false"
      show-icon
      title="当前版本可管理按虚拟网络划分的采集任务和流量记录。Agent 尚未内置 conntrack、NetFlow 或 pcap 采集执行器，开启任务不会自动抓取流量。外部采集器可通过有权限的记录上报接口提交结果。"
    />
    <ElCard class="art-table-card">
      <ArtTableHeader :loading="loading" @refresh="load">
        <template #left>
          <ElSpace wrap>
            <ElSelect
              v-model="networkFilter"
              placeholder="虚拟网络"
              clearable
              filterable
              class="!w-52"
              @change="load"
            >
              <ElOption v-for="n in networks" :key="n.id" :label="n.name" :value="n.id" />
            </ElSelect>
            <ElSelect v-model="typeFilter" placeholder="采集类型" clearable class="!w-32" @change="load">
              <ElOption label="连接跟踪" value="conntrack" />
              <ElOption label="NetFlow" value="netflow" />
              <ElOption label="抓包" value="pcap" />
            </ElSelect>
            <ElSelect v-model="statusFilter" placeholder="状态" clearable class="!w-28" @change="load">
              <ElOption label="运行中" value="running" />
              <ElOption label="已停止" value="stopped" />
              <ElOption label="异常" value="error" />
            </ElSelect>
            <ElInput
              v-model="keyword"
              placeholder="搜索任务名称 / 目标 / 过滤条件"
              clearable
              class="!w-64"
              @keyup.enter="load"
              @clear="load"
            />
            <ElButton @click="load">查询</ElButton>
            <ElButton v-auth="'sdwan:traffic:create'" type="primary" @click="openDialog()">新建采集任务</ElButton>
          </ElSpace>
        </template>
      </ArtTableHeader>

      <ElTable :data="rows" v-loading="loading" border stripe>
        <ElTableColumn prop="name" label="任务名称" min-width="170" show-overflow-tooltip />
        <ElTableColumn label="虚拟网络" min-width="150" show-overflow-tooltip>
          <template #default="{ row }">{{ networkName(row.networkId) }}</template>
        </ElTableColumn>
        <ElTableColumn label="采集范围" width="150">
          <template #default="{ row }">
            <ElTag size="small" :type="row.nodeId && row.nodeId !== '0' ? 'warning' : 'info'">
              {{ row.nodeId && row.nodeId !== '0' ? '指定节点' : '全网节点' }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="采集类型" width="110">
          <template #default="{ row }">
            <ElTag size="small">{{ typeText(row.type) }}</ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn prop="target" label="输出目标" min-width="130" show-overflow-tooltip>
          <template #default="{ row }">{{ row.target || '-' }}</template>
        </ElTableColumn>
        <ElTableColumn prop="interval" label="周期(秒)" width="90" />
        <ElTableColumn label="状态" width="100">
          <template #default="{ row }">
            <ElTag :type="statusType(row.status)" size="small">{{ statusText(row.status) }}</ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="最近运行" width="170">
          <template #default="{ row }">{{ row.lastRunAt ? formatTime(row.lastRunAt) : '尚未运行' }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="240" fixed="right">
          <template #default="{ row }">
            <ElButton link type="primary" @click="viewRecords(row)">结果</ElButton>
            <ElButton
              v-auth="'sdwan:traffic:update'"
              link
              :type="row.status === 'running' ? 'warning' : 'success'"
              @click="toggle(row)"
            >
              {{ row.status === 'running' ? '停止' : '开启' }}
            </ElButton>
            <ElButton v-auth="'sdwan:traffic:update'" link type="primary" @click="openDialog(row)">编辑</ElButton>
            <ElButton v-auth="'sdwan:traffic:delete'" link type="danger" @click="remove(row)">删除</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>

      <ElPagination
        v-if="total > pageSize"
        class="mt-3 justify-end"
        :current-page="page"
        :page-size="pageSize"
        :total="total"
        layout="total, prev, pager, next"
        @current-change="(p: number) => { page = p; load() }"
      />
    </ElCard>

    <ElDialog v-model="visible" :title="editingId ? '编辑采集任务' : '新建采集任务'" width="620px" align-center destroy-on-close>
      <ElForm ref="formRef" :model="form" :rules="rules" label-width="96px">
        <ElFormItem label="任务名称" prop="name">
          <ElInput v-model.trim="form.name" placeholder="如 上海分支连接跟踪" maxlength="128" />
        </ElFormItem>
        <ElFormItem label="虚拟网络" prop="networkId">
          <ElSelect
            v-model="form.networkId"
            placeholder="选择要采集的虚拟网络"
            filterable
            class="!w-full"
            :disabled="!!editingId"
          >
            <ElOption v-for="n in networks" :key="n.id" :label="n.name" :value="n.id" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="采集范围">
          <ElSelect v-model="form.nodeId" placeholder="全网节点（不限）" clearable filterable class="!w-full">
            <ElOption label="全网节点（不限）" value="" />
            <ElOption v-for="nd in nodes" :key="nd.id" :label="nd.name || nd.sn" :value="nd.id" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="采集类型" prop="type">
          <ElRadioGroup v-model="form.type">
            <ElRadio value="conntrack">连接跟踪</ElRadio>
            <ElRadio value="netflow">NetFlow</ElRadio>
            <ElRadio value="pcap">抓包</ElRadio>
          </ElRadioGroup>
        </ElFormItem>
        <ElFormItem label="过滤条件">
          <ElInput v-model.trim="form.filter" placeholder="如 port 443 / host 10.0.0.5（可选）" />
        </ElFormItem>
        <ElFormItem label="输出目标">
          <ElInput v-model.trim="form.target" placeholder="如 syslog 服务器或存储路径（可选）" maxlength="255" />
        </ElFormItem>
        <ElFormItem label="采集周期">
          <ElInputNumber v-model="form.interval" :min="5" :max="86400" :step="5" class="!w-40" />
          <span class="unit-hint">秒</span>
        </ElFormItem>
        <ElFormItem label="备注">
          <ElInput v-model.trim="form.remark" type="textarea" :rows="2" maxlength="255" placeholder="备注（可选）" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="visible = false">取消</ElButton>
        <ElButton type="primary" :loading="submitting" @click="submit">保存</ElButton>
      </template>
    </ElDialog>

    <!-- 查看某个任务采集到的流量记录 -->
    <ElDialog
      v-model="recordsVisible"
      :title="`采集结果：${currentTask?.name || ''}`"
      width="960px"
      align-center
      destroy-on-close
    >
      <ElTable :data="records" v-loading="recordsLoading" border stripe max-height="440">
        <ElTableColumn prop="startedAt" label="开始时间" width="170">
          <template #default="{ row }">{{ row.startedAt ? formatTime(row.startedAt) : '-' }}</template>
        </ElTableColumn>
        <ElTableColumn prop="src" label="源地址" min-width="130" show-overflow-tooltip />
        <ElTableColumn label="源端口" width="80">
          <template #default="{ row }">{{ row.srcPort || '-' }}</template>
        </ElTableColumn>
        <ElTableColumn prop="dst" label="目的地址" min-width="130" show-overflow-tooltip />
        <ElTableColumn label="目的端口" width="90">
          <template #default="{ row }">{{ row.dstPort || '-' }}</template>
        </ElTableColumn>
        <ElTableColumn prop="protocol" label="协议" width="80" />
        <ElTableColumn prop="app" label="应用" width="100" show-overflow-tooltip>
          <template #default="{ row }">{{ row.app || '-' }}</template>
        </ElTableColumn>
        <ElTableColumn label="字节" width="100">
          <template #default="{ row }">{{ formatBytes(row.bytes) }}</template>
        </ElTableColumn>
        <ElTableColumn prop="packets" label="报文数" width="90" />
      </ElTable>
      <ElPagination
        v-if="recordsTotal > recordsPageSize"
        class="mt-3 justify-end"
        :current-page="recordsPage"
        :page-size="recordsPageSize"
        :total="recordsTotal"
        layout="total, prev, pager, next"
        @current-change="(p: number) => { recordsPage = p; loadRecords() }"
      />
      <template #footer>
        <ElButton @click="recordsVisible = false">关闭</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'
  import {
    fetchSdwanTrafficTasks,
    createSdwanTrafficTask,
    updateSdwanTrafficTask,
    setSdwanTrafficTaskStatus,
    deleteSdwanTrafficTask,
    fetchSdwanTrafficRecords,
    fetchSdwanNetworks,
    fetchSdwanNodes,
    type SdwanTrafficTask,
    type SdwanTrafficRecord,
    type SdwanNetwork
  } from '@/api/sdwan'

  defineOptions({ name: 'SdwanTraffic' })

  const loading = ref(false)
  const submitting = ref(false)
  const rows = ref<SdwanTrafficTask[]>([])
  const networks = ref<SdwanNetwork[]>([])
  const nodes = ref<any[]>([])

  const networkFilter = ref('')
  const typeFilter = ref('')
  const statusFilter = ref('')
  const keyword = ref('')
  const page = ref(1)
  const pageSize = ref(20)
  const total = ref(0)

  const visible = ref(false)
  const editingId = ref('')
  const formRef = ref<FormInstance>()
  const form = reactive({
    name: '',
    networkId: '',
    nodeId: '',
    type: 'conntrack',
    filter: '',
    target: '',
    interval: 60,
    remark: ''
  })
  const rules: FormRules = {
    name: [{ required: true, message: '请输入任务名称', trigger: 'blur' }],
    networkId: [{ required: true, message: '请选择虚拟网络', trigger: 'change' }],
    type: [{ required: true, message: '请选择采集类型', trigger: 'change' }]
  }

  const recordsVisible = ref(false)
  const recordsLoading = ref(false)
  const records = ref<SdwanTrafficRecord[]>([])
  const recordsPage = ref(1)
  const recordsPageSize = ref(10)
  const recordsTotal = ref(0)
  const currentTask = ref<SdwanTrafficTask | null>(null)

  const typeText = (t: string) => ({ conntrack: '连接跟踪', netflow: 'NetFlow', pcap: '抓包' })[t] || t
  const statusText = (s: string) => ({ running: '运行中', stopped: '已停止', error: '异常' })[s] || s
  const statusType = (s: string) => (s === 'running' ? 'success' : s === 'error' ? 'danger' : 'info')
  const networkName = (id: string) => networks.value.find((n) => n.id === id)?.name || id
  const formatBytes = (v?: number) => {
    if (!v) return '0'
    const units = ['B', 'KB', 'MB', 'GB', 'TB']
    let n = v
    let i = 0
    while (n >= 1024 && i < units.length - 1) {
      n /= 1024
      i++
    }
    return `${n.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
  }

  const loadNetworks = async () => {
    const res = await fetchSdwanNetworks({ current: 1, size: 200 })
    networks.value = res.records || []
  }

  const loadNodes = async () => {
    const res = await fetchSdwanNodes({ current: 1, size: 200 })
    nodes.value = res.records || []
  }

  const load = async () => {
    loading.value = true
    try {
      const list = await fetchSdwanTrafficTasks({
        networkId: networkFilter.value || undefined,
        type: typeFilter.value || undefined,
        status: statusFilter.value || undefined,
        keyword: keyword.value || undefined
      })
      rows.value = list || []
      total.value = rows.value.length
    } finally {
      loading.value = false
    }
  }

  const openDialog = (row?: SdwanTrafficTask) => {
    editingId.value = row?.id || ''
    Object.assign(form, {
      name: row?.name || '',
      networkId: row?.networkId || '',
      nodeId: row?.nodeId && row.nodeId !== '0' ? row.nodeId : '',
      type: row?.type || 'conntrack',
      filter: row?.filter || '',
      target: row?.target || '',
      interval: row?.interval || 60,
      remark: row?.remark || ''
    })
    visible.value = true
  }

  const submit = async () => {
    if (!formRef.value) return
    const valid = await formRef.value.validate()
    if (!valid) return
    submitting.value = true
    try {
      const payload = {
        name: form.name,
        networkId: form.networkId,
        nodeId: form.nodeId || undefined,
        type: form.type,
        filter: form.filter || undefined,
        target: form.target || undefined,
        interval: form.interval || undefined,
        remark: form.remark || undefined
      }
      if (editingId.value) {
        await updateSdwanTrafficTask(editingId.value, payload)
      } else {
        await createSdwanTrafficTask(payload)
      }
      visible.value = false
      await load()
    } finally {
      submitting.value = false
    }
  }

  const toggle = async (row: SdwanTrafficTask) => {
    const next = row.status === 'running' ? 'stopped' : 'running'
    try {
      await setSdwanTrafficTaskStatus(row.id, next)
      await load()
    } catch {
      // 错误提示由 http 层统一弹出
    }
  }

  const remove = async (row: SdwanTrafficTask) => {
    await ElMessageBox.confirm(
      `确定删除采集任务「${row.name}」？已采集的历史流量记录会保留。`,
      '删除采集任务',
      { type: 'warning' }
    )
    try {
      await deleteSdwanTrafficTask(row.id)
      await load()
    } catch {
      // 错误提示由 http 层统一弹出
    }
  }

  const viewRecords = async (row: SdwanTrafficTask) => {
    currentTask.value = row
    recordsPage.value = 1
    recordsVisible.value = true
    await loadRecords()
  }

  const loadRecords = async () => {
    if (!currentTask.value) return
    recordsLoading.value = true
    try {
      const res = await fetchSdwanTrafficRecords({
        taskId: currentTask.value.id,
        page: recordsPage.value,
        pageSize: recordsPageSize.value
      })
      records.value = (res as any)?.records || []
      recordsTotal.value = (res as any)?.total || 0
      if (!records.value.length) ElMessage.info('该任务暂未采集到流量记录')
    } finally {
      recordsLoading.value = false
    }
  }

  onMounted(async () => {
    await Promise.all([loadNetworks(), loadNodes()])
    await load()
  })
</script>

<style scoped lang="scss">
  .unit-hint {
    margin-left: 8px;
    color: var(--el-text-color-secondary);
  }
</style>
