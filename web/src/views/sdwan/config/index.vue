<!-- SDWAN 配置下发 -->
<template>
  <div class="sdwan-config-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader v-model:columns="columnChecks" :loading="loading" @refresh="refreshData">
        <template #left>
          <ElSpace wrap>
            <ElSelect
              v-model="nodeId"
              clearable
              filterable
              remote
              reserve-keyword
              :remote-method="searchNodes"
              :loading="nodeOptionsLoading"
              placeholder="按名称或序列号选节点"
              class="!w-60"
              @change="handleSearch"
            >
              <ElOption
                v-for="item in nodeOptions"
                :key="item.id"
                :label="nodeOptionLabel(item)"
                :value="item.id"
              />
            </ElSelect>
            <ElSelect
              v-model="networkId"
              clearable
              filterable
              remote
              reserve-keyword
              :remote-method="searchNetworks"
              :loading="networkOptionsLoading"
              placeholder="按名称或编码选网络"
              class="!w-60"
              @change="handleSearch"
            >
              <ElOption
                v-for="item in networkOptions"
                :key="item.id"
                :label="networkOptionLabel(item)"
                :value="item.id"
              />
            </ElSelect>
            <ElSelect v-model="kind" placeholder="全部类型" clearable class="!w-32" @change="handleSearch">
              <ElOption label="全量" value="full" />
              <ElOption label="增量" value="incremental" />
            </ElSelect>
            <ElSelect v-model="status" placeholder="全部状态" clearable class="!w-32" @change="handleSearch">
              <ElOption label="待下发" value="pending" />
              <ElOption label="已下发" value="delivered" />
              <ElOption label="已回执" value="acked" />
              <ElOption label="失败" value="failed" />
            </ElSelect>
            <ElButton type="primary" @click="handleSearch">查询</ElButton>
            <ElButton @click="handleReset">重置</ElButton>
          </ElSpace>
        </template>
      </ArtTableHeader>

      <div class="mb-3 flex flex-wrap items-center gap-3">
        <ElButton v-auth="'sdwan:config:compile'" type="primary" @click="openCompileDialog" v-ripple>
          编译节点配置
        </ElButton>
      </div>

      <ArtTable
        :loading="loading"
        :columns="columns"
        :data="data"
        :pagination="pagination"
        @pagination:size-change="handleSizeChange"
        @pagination:current-change="handleCurrentChange"
      />
    </ElCard>

    <!-- 编译配置 -->
    <ElDialog v-model="compileVisible" title="编译节点配置" width="580px" align-center destroy-on-close>
      <ElForm ref="compileFormRef" :model="compileForm" :rules="compileRules" label-width="110px">
        <ElFormItem label="目标节点" prop="nodeId">
          <ElSelect
            v-model="compileForm.nodeId"
            class="w-full"
            filterable
            remote
            reserve-keyword
            :remote-method="searchNodes"
            :loading="nodeOptionsLoading"
            placeholder="输入节点名称或序列号搜索"
          >
            <ElOption
              v-for="item in nodeOptions"
              :key="item.id"
              :label="nodeOptionLabel(item)"
              :value="item.id"
            />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="虚拟网络" prop="networkId">
          <ElSelect
            v-model="compileForm.networkId"
            class="w-full"
            filterable
            remote
            reserve-keyword
            :remote-method="searchNetworks"
            :loading="networkOptionsLoading"
            placeholder="输入网络名称或编码搜索"
          >
            <ElOption
              v-for="item in networkOptions"
              :key="item.id"
              :label="networkOptionLabel(item)"
              :value="item.id"
            />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="配置目录（可选）">
          <ElInput v-model.trim="compileForm.rootDir" placeholder="通常留空，使用设备默认目录" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="compileVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="compiling" @click="handleCompile">编译</ElButton>
      </template>
    </ElDialog>

    <!-- 编译结果 -->
    <ElDialog v-model="bundleVisible" title="配置编译结果" width="760px" align-center destroy-on-close>
      <ElDescriptions :column="2" border>
        <ElDescriptionsItem label="目标节点">
          <span :title="bundle?.nodeId">{{ displayNode(bundle?.nodeId) }}</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="虚拟网络">
          <span :title="bundle?.networkId">{{ displayNetwork(bundle?.networkId) }}</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="下发 ID">{{ bundle?.deliveryId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="版本">{{ bundle?.version ?? '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="是否变更">{{ bundle?.unchanged ? '否（内容未变化）' : '是' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="指纹">
          <span class="break-all">{{ bundle?.fingerprint || '-' }}</span>
        </ElDescriptionsItem>
      </ElDescriptions>
      <div class="mt-4">
        <div class="mb-2 text-sm text-g-600 dark:text-g-400">配置载荷</div>
        <ElInput :model-value="bundle?.payload || ''" type="textarea" :rows="10" readonly />
      </div>
      <template #footer>
        <ElButton @click="bundleVisible = false">关闭</ElButton>
        <ElButton
          v-if="bundle?.deliveryId"
          v-auth="'sdwan:config:deliver'"
          type="primary"
          :loading="delivering"
          @click="handleDeliverBundle"
        >
          立即下发
        </ElButton>
      </template>
    </ElDialog>

    <!-- 载荷查看 -->
    <ElDialog v-model="payloadVisible" title="配置载荷" width="760px" align-center destroy-on-close>
      <ElInput :model-value="payloadContent" type="textarea" :rows="16" readonly />
      <template #footer>
        <ElButton @click="payloadVisible = false">关闭</ElButton>
      </template>
    </ElDialog>

    <!-- 回执 -->
    <ElDialog v-model="ackVisible" title="配置回执" width="520px" align-center destroy-on-close>
      <ElForm ref="ackFormRef" :model="ackForm" :rules="ackRules" label-width="100px">
        <ElFormItem label="下发 ID">
          <ElInput :model-value="ackForm.deliveryId" disabled />
        </ElFormItem>
        <ElFormItem label="配置版本">
          <ElInputNumber v-model="ackForm.version" :min="1" controls-position="right" />
        </ElFormItem>
        <ElFormItem label="回执结果">
          <ElSwitch v-model="ackForm.success" active-text="成功" inactive-text="失败" />
        </ElFormItem>
        <ElFormItem v-if="!ackForm.success" label="错误信息" prop="error">
          <ElInput v-model="ackForm.error" type="textarea" :rows="2" maxlength="255" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="ackVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="acking" @click="handleAck">提交回执</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import ArtButtonMore from '@/components/core/forms/art-button-more/index.vue'
  import type { ButtonMoreItem } from '@/components/core/forms/art-button-more/index.vue'
  import { useTable } from '@/hooks/core/useTable'
  import {
    fetchSdwanConfigDeliveries,
    fetchSdwanNodes,
    fetchSdwanNetworks,
    compileSdwanNodeConfig,
    deliverSdwanConfig,
    ackSdwanConfigDelivery,
    type SdwanConfigDelivery,
    type SdwanNode,
    type SdwanNetwork,
    type SdwanConfigBundle
  } from '@/api/sdwan'
  import { ElTag, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanConfig' })

  const nodeId = ref('')
  const networkId = ref('')
  const kind = ref<string | undefined>(undefined)
  const status = ref<string | undefined>(undefined)
  const nodeOptions = ref<SdwanNode[]>([])
  const networkOptions = ref<SdwanNetwork[]>([])
  const nodeOptionsLoading = ref(false)
  const networkOptionsLoading = ref(false)
  const compileForm = reactive({ nodeId: '', networkId: '', rootDir: '' })

  const nodeOptionLabel = (node: SdwanNode) => {
    const name = node.name || node.hostname || node.sn || '未命名节点'
    return `${name}（${node.sn || node.hostname || node.id}）`
  }

  const networkOptionLabel = (network: SdwanNetwork) =>
    `${network.name}（${network.code || network.cidr}）`

  const displayNode = (id?: string) => {
    const node = nodeOptions.value.find((item) => item.id === id)
    return node ? node.name || node.hostname || node.sn || `节点 ${id}` : id ? `节点 ${id}` : '-'
  }

  const displayNetwork = (id?: string) =>
    networkOptions.value.find((item) => item.id === id)?.name || (id ? `网络 ${id}` : '-')

  const statusText: Record<string, string> = {
    pending: '待下发',
    delivered: '已下发',
    acked: '已回执',
    failed: '失败'
  }

  const statusTag: Record<string, string> = {
    pending: 'info',
    delivered: 'warning',
    acked: 'success',
    failed: 'danger'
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
      apiFn: fetchSdwanConfigDeliveries,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 50, label: '序号' },
        {
          prop: 'nodeId',
          label: '节点',
          minWidth: 150,
          showOverflowTooltip: true,
          formatter: (row: SdwanConfigDelivery) => displayNode(row.nodeId)
        },
        {
          prop: 'networkId',
          label: '虚拟网络',
          minWidth: 150,
          showOverflowTooltip: true,
          formatter: (row: SdwanConfigDelivery) => displayNetwork(row.networkId)
        },
        { prop: 'version', label: '版本', width: 70 },
        { prop: 'kind', label: '类型', width: 90 },
        {
          prop: 'status',
          label: '状态',
          width: 90,
          formatter: (row: SdwanConfigDelivery) =>
            h(
              ElTag,
              { type: (statusTag[row.status || ''] || 'info') as any, size: 'small' },
              () => statusText[row.status || ''] || row.status || '-'
            )
        },
        {
          prop: 'deliveredAt',
          label: '下发时间',
          width: 150,
          formatter: (row: SdwanConfigDelivery) => formatTime(row.deliveredAt)
        },
        {
          prop: 'ackedAt',
          label: '回执时间',
          width: 150,
          formatter: (row: SdwanConfigDelivery) => formatTime(row.ackedAt)
        },
        { prop: 'error', label: '错误信息', minWidth: 140, showOverflowTooltip: true },
        {
          prop: 'createTime',
          label: '创建时间',
          width: 150,
          visible: false,
          formatter: (row: SdwanConfigDelivery) => formatTime(row.createTime)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 80,
          fixed: 'right',
          formatter: (row: SdwanConfigDelivery) =>
            h(ArtButtonMore, {
              list: [
                { key: 'payload', label: '查看载荷', icon: 'ri:file-code-line' },
                {
                  key: 'deliver',
                  label: '下发',
                  icon: 'ri:send-plane-2-line',
                  auth: 'sdwan:config:deliver',
                  disabled: row.status === 'acked'
                },
                {
                  key: 'ack',
                  label: '回执',
                  icon: 'ri:check-double-line',
                  auth: 'sdwan:config:ack'
                }
              ],
              onClick: (item: ButtonMoreItem) => {
                if (item.key === 'payload') showPayload(row)
                else if (item.key === 'deliver') handleDeliverRow(row)
                else openAckDialog(row)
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
      kind: kind.value,
      status: status.value
    })
    getData()
  }

  const handleReset = () => {
    nodeId.value = ''
    networkId.value = ''
    kind.value = undefined
    status.value = undefined
    resetSearchParams()
    getData()
  }

  // 载荷查看
  const payloadVisible = ref(false)
  const payloadContent = ref('')
  const showPayload = (row: SdwanConfigDelivery) => {
    payloadContent.value = row.payload || ''
    payloadVisible.value = true
  }

  // 编译
  const compileVisible = ref(false)
  const compiling = ref(false)
  const compileFormRef = ref<FormInstance>()
  const compileRules: FormRules = {
    nodeId: [{ required: true, message: '请选择目标节点', trigger: 'change' }],
    networkId: [{ required: true, message: '请选择虚拟网络', trigger: 'change' }]
  }

  const bundleVisible = ref(false)
  const bundle = ref<SdwanConfigBundle | null>(null)
  const delivering = ref(false)

  const openCompileDialog = () => {
    compileFormRef.value?.clearValidate()
    Object.assign(compileForm, { nodeId: '', networkId: '', rootDir: '' })
    compileVisible.value = true
  }

  const searchNodes = async (keyword = '') => {
    nodeOptionsLoading.value = true
    try {
      const result = await fetchSdwanNodes({
        current: 1,
        size: 200,
        keyword: keyword.trim() || undefined
      })
      nodeOptions.value = result.records
    } catch {
      nodeOptions.value = []
    } finally {
      nodeOptionsLoading.value = false
    }
  }

  const searchNetworks = async (keyword = '') => {
    networkOptionsLoading.value = true
    try {
      const result = await fetchSdwanNetworks({
        current: 1,
        size: 200,
        keyword: keyword.trim() || undefined
      })
      networkOptions.value = result.records
    } catch {
      networkOptions.value = []
    } finally {
      networkOptionsLoading.value = false
    }
  }

  const handleCompile = async () => {
    if (!compileFormRef.value) return
    const valid = await compileFormRef.value.validate().catch(() => false)
    if (!valid) return
    compiling.value = true
    try {
      bundle.value = await compileSdwanNodeConfig({
        nodeId: compileForm.nodeId,
        networkId: compileForm.networkId,
        rootDir: compileForm.rootDir || undefined
      })
      compileVisible.value = false
      bundleVisible.value = true
      refreshData()
    } finally {
      compiling.value = false
    }
  }

  const handleDeliverBundle = async () => {
    if (!bundle.value?.deliveryId) return
    delivering.value = true
    try {
      await deliverSdwanConfig(bundle.value.deliveryId)
      bundleVisible.value = false
      refreshData()
    } finally {
      delivering.value = false
    }
  }

  // 下发
  const handleDeliverRow = async (row: SdwanConfigDelivery) => {
    try {
      await ElMessageBox.confirm(`确定向节点 ${row.nodeId} 下发版本 v${row.version} 配置吗？`, '下发确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deliverSdwanConfig(row.id)
    refreshData()
  }

  // 回执
  const ackVisible = ref(false)
  const acking = ref(false)
  const ackFormRef = ref<FormInstance>()
  const ackForm = reactive({ deliveryId: '', version: 1, success: true, error: '' })
  const ackRules: FormRules = {
    error: [{ required: true, message: '请输入错误信息', trigger: 'blur' }]
  }

  const openAckDialog = (row: SdwanConfigDelivery) => {
    ackFormRef.value?.clearValidate()
    Object.assign(ackForm, {
      deliveryId: row.id,
      version: row.version || 1,
      success: true,
      error: ''
    })
    ackVisible.value = true
  }

  const handleAck = async () => {
    if (!ackFormRef.value) return
    const valid = await ackFormRef.value.validate().catch(() => false)
    if (!valid) return
    acking.value = true
    try {
      await ackSdwanConfigDelivery(ackForm.deliveryId, {
        version: ackForm.version,
        success: ackForm.success,
        error: ackForm.success ? undefined : ackForm.error
      })
      ackVisible.value = false
      refreshData()
    } finally {
      acking.value = false
    }
  }

  onMounted(() => {
    void searchNodes()
    void searchNetworks()
  })
</script>

<style scoped>
  .break-all {
    word-break: break-all;
  }
</style>
