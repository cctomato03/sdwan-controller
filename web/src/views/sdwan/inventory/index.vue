<!-- SDWAN 设备库存（仓储台账 + 出库/调拨/退回/报废） -->
<template>
  <div class="sdwan-inventory-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader :loading="loading" @refresh="refreshData">
        <template #left>
          <ElSpace wrap>
            <ElInput v-model="query.keyword" placeholder="设备标识 / SN / 项目 / 批次" clearable class="!w-64" @keyup.enter="getData" @clear="getData" />
            <ElSelect v-model="query.status" placeholder="全部状态" clearable class="!w-32" @change="getData">
              <ElOption v-for="(label, value) in statusMap" :key="value" :label="label" :value="value" />
            </ElSelect>
            <ElSelect v-model="query.modelId" placeholder="全部型号" clearable filterable class="!w-44" @change="getData">
              <ElOption v-for="m in models" :key="m.id" :label="m.name" :value="m.id" />
            </ElSelect>
            <ElSelect v-model="query.warehouseId" placeholder="全部仓库" clearable filterable class="!w-40" @change="getData">
              <ElOption v-for="w in warehouses" :key="w.id" :label="w.name" :value="w.id" />
            </ElSelect>
            <ElButton type="primary" @click="getData">查询</ElButton>
            <ElButton @click="reset">重置</ElButton>
            <ElButton v-auth="'sdwan:inventory:create'" type="primary" @click="openInbound()">设备入库</ElButton>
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

    <!-- 入库/编辑 -->
    <ElDialog v-model="dialogVisible" :title="editingId ? '编辑设备' : '设备入库'" width="680px" align-center destroy-on-close>
      <ElAlert
        type="info"
        :closable="false"
        show-icon
        class="mb-3"
        title="设备唯一标识由设备安装时生成，印在设备标签或设备本地管理界面首页；入库后不可修改。"
      />
      <ElForm ref="formRef" :model="form" :rules="rules" label-width="110px">
        <ElRow :gutter="16">
          <ElCol :span="12">
            <ElFormItem label="设备唯一标识" prop="deviceId">
              <ElInput v-model.trim="form.deviceId" :disabled="!!editingId" placeholder="如 3f2a9c1e-5b7d-4e11-9a0c-1d2e3f4a5b6c" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="序列号 SN"><ElInput v-model.trim="form.sn" :disabled="!!editingId" /></ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="设备型号" prop="modelId">
              <ElSelect v-model="form.modelId" filterable class="w-full">
                <ElOption v-for="m in models" :key="m.id" :label="`${m.name}（${m.code}）`" :value="m.id" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="入库仓库" prop="warehouseId">
              <ElSelect v-model="form.warehouseId" :disabled="!!editingId" filterable class="w-full">
                <ElOption v-for="w in warehouses" :key="w.id" :label="`${w.name}（${w.code}）`" :value="w.id" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="所属项目">
              <ElSelect v-model="form.projectId" clearable filterable placeholder="可选：入库即归属项目" class="w-full" @change="onFormProjectChange">
                <ElOption v-for="pr in projects" :key="pr.id" :label="`${pr.name}（${pr.code}）`" :value="pr.id" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12"><ElFormItem label="客户"><ElInput v-model.trim="form.customer" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="批次号"><ElInput v-model.trim="form.batchNo" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="固件版本"><ElInput v-model.trim="form.firmware" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="采购日期"><ElDatePicker v-model="form.purchaseAt" type="date" value-format="YYYY-MM-DDTHH:mm:ssZ" class="w-full" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="保修到期"><ElDatePicker v-model="form.warrantyUntil" type="date" value-format="YYYY-MM-DDTHH:mm:ssZ" class="w-full" /></ElFormItem></ElCol>
          <ElCol :span="24"><ElFormItem label="备注"><ElInput v-model.trim="form.remarkInfo" type="textarea" :rows="2" /></ElFormItem></ElCol>
        </ElRow>
      </ElForm>
      <template #footer>
        <ElButton @click="dialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="submitting" @click="submit">{{ editingId ? '保存' : '入库' }}</ElButton>
      </template>
    </ElDialog>

    <!-- 库存动作 -->
    <ElDialog v-model="actionVisible" :title="`库存操作：${actionMap[actionType] || ''}`" width="520px" align-center destroy-on-close>
      <ElForm label-width="100px">
        <ElFormItem label="设备"><span class="font-medium">{{ actionRow?.deviceId }}</span></ElFormItem>
        <ElFormItem v-if="actionType === 'transfer' || actionType === 'return'" label="目标仓库">
          <ElSelect v-model="actionForm.warehouseId" filterable class="w-full">
            <ElOption v-for="w in warehouses" :key="w.id" :label="w.name" :value="w.id" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem v-if="actionType === 'outbound' || actionType === 'reserve'" label="项目" required>
          <ElSelect
            v-model="actionForm.projectId"
            filterable
            placeholder="选择出库/预留的目标项目"
            class="w-full"
            @change="onActionProjectChange"
          >
            <ElOption v-for="pr in enabledProjects" :key="pr.id" :label="`${pr.name}（${pr.code}）`" :value="pr.id" />
          </ElSelect>
          <div class="mt-1 text-xs text-gray-400">项目在「SDWAN → 项目档案」维护，未创建项目时请先新增</div>
        </ElFormItem>
        <ElFormItem v-if="actionType === 'outbound' || actionType === 'reserve'" label="客户">
          <ElInput v-model.trim="actionForm.customer" />
        </ElFormItem>
        <ElFormItem label="说明"><ElInput v-model.trim="actionForm.reason" type="textarea" :rows="2" placeholder="经办说明，写入流水" /></ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="actionVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="submitting" @click="submitAction">确定</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, ElTag, type FormInstance, type FormRules } from 'element-plus'
  import { h } from 'vue'
  import { useTable } from '@/hooks/core/useTable'
  import {
    fetchSdwanInventoryDevices,
    createSdwanInventoryDevice,
    updateSdwanInventoryDevice,
    deleteSdwanInventoryDevice,
    changeSdwanInventoryStatus,
    fetchSdwanDeviceModels,
    fetchSdwanWarehouses,
    fetchSdwanProjects,
    type SdwanInventoryDevice,
    type SdwanDeviceModel,
    type SdwanWarehouse,
    type SdwanProject
  } from '@/api/sdwan'

  const statusMap: Record<string, string> = {
    in_stock: '在库', reserved: '已预留', shipped: '已出库', deployed: '已部署', returned: '已退回', scrapped: '已报废'
  }
  const statusTag: Record<string, string> = {
    in_stock: 'info', reserved: 'warning', shipped: 'primary', deployed: 'success', returned: 'warning', scrapped: 'danger'
  }
  const actionMap: Record<string, string> = {
    reserve: '预留', outbound: '出库', transfer: '调拨', return: '退回', restock: '重新入库', scrap: '报废'
  }
  const formatted = (row: SdwanInventoryDevice) => {
    const s = row.status || 'in_stock'
    return h(ElTag, { type: (statusTag[s] || 'info') as any, size: 'small' }, () => statusMap[s] || s)
  }

  const models = ref<SdwanDeviceModel[]>([])
  const warehouses = ref<SdwanWarehouse[]>([])
  const projects = ref<SdwanProject[]>([])
  const enabledProjects = ref<SdwanProject[]>([])
  const query = reactive<{ keyword: string; status: string | undefined; modelId: string | undefined; warehouseId: string | undefined }>({
    keyword: '', status: undefined, modelId: undefined, warehouseId: undefined
  })
  const {
    columns, data, loading, pagination, getData, resetSearchParams,
    handleSizeChange, handleCurrentChange, refreshData, refreshCreate, refreshUpdate, refreshRemove
  } = useTable({
    core: {
      apiFn: (params: Record<string, any>) =>
        fetchSdwanInventoryDevices({
          ...params,
          keyword: query.keyword || undefined,
          status: query.status,
          modelId: query.modelId,
          warehouseId: query.warehouseId
        }),
      columnsFactory: () => [
        { prop: 'deviceId', label: '设备唯一标识', minWidth: 230, showOverflowTooltip: true },
        { prop: 'sn', label: '序列号', minWidth: 120 },
        { prop: 'modelCode', label: '型号', minWidth: 110 },
        { prop: 'warehouseCode', label: '仓库', minWidth: 100 },
        { prop: 'status', label: '状态', width: 100, formatter: (row: SdwanInventoryDevice) => formatted(row) },
        { prop: 'project', label: '项目/客户', minWidth: 170, formatter: (row: SdwanInventoryDevice) => [row.project, row.customer].filter(Boolean).join(' / ') || '-' },
        { prop: 'batchNo', label: '批次', width: 110 },
        { prop: 'lastSeen', label: '最近在线', width: 170, formatter: (row: SdwanInventoryDevice) => row.lastSeen || '-' },
        {
          prop: 'operation',
          label: '操作',
          width: 240,
          fixed: 'right',
          formatter: (row: SdwanInventoryDevice) =>
            h('div', { class: 'flex flex-wrap gap-1' }, [
              h(ElTag, { type: 'primary', size: 'small', class: 'cursor-pointer', onClick: () => openAction('outbound', row) }, () => '出库'),
              h(ElTag, { type: 'warning', size: 'small', class: 'cursor-pointer', onClick: () => openAction('reserve', row) }, () => '预留'),
              h(ElTag, { type: 'info', size: 'small', class: 'cursor-pointer', onClick: () => openAction('transfer', row) }, () => '调拨'),
              h(ElTag, { type: 'success', size: 'small', class: 'cursor-pointer', onClick: () => openAction('return', row) }, () => '退回'),
              h(ElTag, { type: 'danger', size: 'small', class: 'cursor-pointer', onClick: () => openAction('scrap', row) }, () => '报废')
            ])
        }
      ]
    },
    transform: {
      responseAdapter: (res: any) => ({
        records: res.records || [],
        current: res.current || 1,
        size: res.size || 10,
        total: res.total || 0
      })
    }
  })

  const reset = () => {
    Object.assign(query, { keyword: '', status: undefined, modelId: undefined, warehouseId: undefined })
    resetSearchParams()
    getData()
  }

  // 入库 / 编辑
  const dialogVisible = ref(false)
  const submitting = ref(false)
  const editingId = ref('')
  const formRef = ref<FormInstance>()
  const form = reactive({
    deviceId: '', sn: '', modelId: '', warehouseId: '', project: '', projectId: '', customer: '', batchNo: '',
    firmware: '', purchaseAt: null as string | null, warrantyUntil: null as string | null, remarkInfo: ''
  })
  const rules: FormRules = {
    deviceId: [{ required: true, message: '请输入设备唯一标识', trigger: 'blur' }],
    modelId: [{ required: true, message: '请选择设备型号', trigger: 'change' }],
    warehouseId: [{ required: true, message: '请选择仓库', trigger: 'change' }]
  }
  const openInbound = () => {
    editingId.value = ''
    Object.assign(form, {
      deviceId: '', sn: '', modelId: models.value[0]?.id || '', warehouseId: warehouses.value[0]?.id || '',
      project: '', projectId: '', customer: '', batchNo: '', firmware: '', purchaseAt: null,
      warrantyUntil: null, remarkInfo: ''
    })
    formRef.value?.clearValidate()
    dialogVisible.value = true
  }
  // 入库表单选择项目后，自动带出项目名称与客户
  const onFormProjectChange = (id: string) => {
    const pr = projects.value.find((x) => x.id === id)
    form.project = pr?.name || ''
    if (pr?.customer) form.customer = pr.customer
  }

  const submit = async () => {
    const ok = await formRef.value?.validate().catch(() => false)
    if (!ok) return
    submitting.value = true
    try {
      if (editingId.value) {
        await updateSdwanInventoryDevice(editingId.value, { ...form })
        refreshUpdate()
      } else {
        await createSdwanInventoryDevice({ ...form })
        refreshCreate()
      }
      dialogVisible.value = false
    } finally { submitting.value = false }
  }

  // 库存动作
  // 动作弹窗选择项目后，带出项目名称与客户（提交仍以 projectId 为准）
  const onActionProjectChange = (id: string) => {
    const pr = projects.value.find((x) => x.id === id)
    actionForm.project = pr?.name || ''
    if (pr?.customer) actionForm.customer = pr.customer
  }

  const actionVisible = ref(false)
  const actionType = ref('outbound')
  const actionRow = ref<SdwanInventoryDevice | null>(null)
  const actionForm = reactive({ warehouseId: '', projectId: '', project: '', customer: '', reason: '' })
  const openAction = (type: string, row: SdwanInventoryDevice) => {
    if (type === 'scrap') {
      ElMessageBox.confirm(`确定将设备 ${row.deviceId} 报废？报废后不可再入网。`, '报废确认', { type: 'warning' })
        .then(async () => { await changeSdwanInventoryStatus(row.id, { action: 'scrap', reason: '管理员报废' }); refreshUpdate() })
        .catch(() => {})
      return
    }
    actionType.value = type
    actionRow.value = row
    Object.assign(actionForm, {
      warehouseId: warehouses.value[0]?.id || '', projectId: row.projectId || '', project: row.project || '',
      customer: row.customer || '', reason: ''
    })
    actionVisible.value = true
  }
  const submitAction = async () => {
    if (!actionRow.value) return
    if ((actionType.value === 'outbound' || actionType.value === 'reserve') && !actionForm.projectId) {
      ElMessage.warning('请选择项目（在「SDWAN → 项目档案」维护）')
      return
    }
    if ((actionType.value === 'transfer' || actionType.value === 'return') && !actionForm.warehouseId) {
      ElMessage.warning('请选择目标仓库')
      return
    }
    submitting.value = true
    try {
      await changeSdwanInventoryStatus(actionRow.value.id, { action: actionType.value, ...actionForm })
      actionVisible.value = false
      refreshUpdate()
    } finally { submitting.value = false }
  }

  onMounted(async () => {
    try {
      models.value = await fetchSdwanDeviceModels({ status: 1 })
      warehouses.value = await fetchSdwanWarehouses()
      projects.value = await fetchSdwanProjects()
      enabledProjects.value = projects.value.filter((x) => x.status === 1)
    } catch { /* 页面仍可查看 */ }
  })
  defineExpose({ deleteSdwanInventoryDevice, refreshRemove })
</script>
