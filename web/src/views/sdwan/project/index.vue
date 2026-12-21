<!-- SDWAN 项目档案：设备出库/预留时归属的项目 -->
<template>
  <div class="sdwan-project-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader :loading="loading" @refresh="load">
        <template #left>
          <ElSpace wrap>
            <ElInput
              v-model="keyword"
              placeholder="搜索项目编码 / 名称 / 客户 / 负责人"
              clearable
              class="!w-72"
              @keyup.enter="load"
              @clear="load"
            />
            <ElSelect v-model="statusFilter" placeholder="状态" clearable class="!w-28" @change="load">
              <ElOption label="启用" value="1" />
              <ElOption label="停用" value="0" />
            </ElSelect>
            <ElButton @click="load">查询</ElButton>
            <ElButton v-auth="'sdwan:project:create'" type="primary" @click="openDialog()">新增项目</ElButton>
          </ElSpace>
        </template>
      </ArtTableHeader>

      <ElTable :data="rows" v-loading="loading" border stripe>
        <ElTableColumn prop="code" label="项目编码" width="150" show-overflow-tooltip />
        <ElTableColumn prop="name" label="项目名称" min-width="180" show-overflow-tooltip />
        <ElTableColumn prop="customer" label="客户" min-width="140" show-overflow-tooltip />
        <ElTableColumn prop="owner" label="负责人" width="110" />
        <ElTableColumn label="项目周期" width="200">
          <template #default="{ row }">
            {{ row.startedAt ? formatDate(row.startedAt) : '-' }}
            ~
            {{ row.endedAt ? formatDate(row.endedAt) : '进行中' }}
          </template>
        </ElTableColumn>
        <ElTableColumn label="设备分布" min-width="260">
          <template #default="{ row }">
            <div class="stat-row">
              <ElTag size="small" type="info">共 {{ row.stat?.total || 0 }}</ElTag>
              <ElTag v-if="row.stat?.inStock" size="small">在库 {{ row.stat.inStock }}</ElTag>
              <ElTag v-if="row.stat?.reserved" size="small" type="warning">预留 {{ row.stat.reserved }}</ElTag>
              <ElTag v-if="row.stat?.shipped" size="small" type="primary">已出库 {{ row.stat.shipped }}</ElTag>
              <ElTag v-if="row.stat?.deployed" size="small" type="success">已部署 {{ row.stat.deployed }}</ElTag>
              <ElTag v-if="row.stat?.returned" size="small" type="warning">已退回 {{ row.stat.returned }}</ElTag>
              <ElTag v-if="row.stat?.scrapped" size="small" type="danger">已报废 {{ row.stat.scrapped }}</ElTag>
            </div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="90">
          <template #default="{ row }">
            <ElTag :type="row.status === 1 ? 'success' : 'info'" size="small">
              {{ row.status === 1 ? '启用' : '停用' }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="210" fixed="right">
          <template #default="{ row }">
            <ElButton link type="primary" @click="viewDevices(row)">设备</ElButton>
            <ElButton v-auth="'sdwan:project:update'" link type="primary" @click="openDialog(row)">编辑</ElButton>
            <ElButton v-auth="'sdwan:project:delete'" link type="danger" @click="remove(row)">删除</ElButton>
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

    <ElDialog v-model="visible" :title="editingId ? '编辑项目' : '新增项目'" width="640px" align-center destroy-on-close>
      <ElForm ref="formRef" :model="form" :rules="rules" label-width="96px">
        <ElRow :gutter="12">
          <ElCol :span="12">
            <ElFormItem label="项目编码" prop="code">
              <ElInput v-model.trim="form.code" placeholder="如 sh-demo-2026" :disabled="!!editingId" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="项目名称" prop="name">
              <ElInput v-model.trim="form.name" placeholder="如 上海示范项目" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="客户">
              <ElInput v-model.trim="form.customer" placeholder="客户名称" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="负责人">
              <ElInput v-model.trim="form.owner" placeholder="项目负责人" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="联系人">
              <ElInput v-model.trim="form.contact" placeholder="现场联系人" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="联系电话">
              <ElInput v-model.trim="form.phone" placeholder="联系电话" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="项目地址">
              <ElInput v-model.trim="form.location" placeholder="项目现场地址" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="开始时间">
              <ElDatePicker v-model="form.startedAt" type="date" value-format="YYYY-MM-DDTHH:mm:ss+08:00" class="!w-full" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="结束时间">
              <ElDatePicker v-model="form.endedAt" type="date" value-format="YYYY-MM-DDTHH:mm:ss+08:00" class="!w-full" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="状态">
              <ElRadioGroup v-model="form.status">
                <ElRadio :value="1">启用</ElRadio>
                <ElRadio :value="0">停用</ElRadio>
              </ElRadioGroup>
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="说明">
              <ElInput v-model="form.description" type="textarea" :rows="3" placeholder="项目说明（可选）" />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
      <template #footer>
        <ElButton @click="visible = false">取消</ElButton>
        <ElButton type="primary" :loading="submitting" @click="submit">保存</ElButton>
      </template>
    </ElDialog>

    <!-- 查看项目下的设备（跳转到设备库存并带 projectId 过滤） -->
    <ElDialog v-model="devicesVisible" :title="`项目设备：${currentProject?.name || ''}`" width="900px" align-center destroy-on-close>
      <ElTable :data="devices" v-loading="devicesLoading" border stripe>
        <ElTableColumn prop="deviceId" label="设备标识" min-width="230" show-overflow-tooltip />
        <ElTableColumn prop="sn" label="序列号" min-width="120" />
        <ElTableColumn prop="modelCode" label="型号" width="130" />
        <ElTableColumn prop="warehouseCode" label="仓库" width="120" />
        <ElTableColumn label="状态" width="100">
          <template #default="{ row }">
            <ElTag size="small" :type="statusType(row.status)">{{ statusText(row.status) }}</ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="关联节点" width="120">
          <template #default="{ row }">{{ row.nodeId && row.nodeId !== '0' ? '已入网' : '-' }}</template>
        </ElTableColumn>
      </ElTable>
      <template #footer>
        <ElButton @click="devicesVisible = false">关闭</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import {
    fetchSdwanProjects,
    createSdwanProject,
    updateSdwanProject,
    deleteSdwanProject,
    fetchSdwanInventoryDevices,
    type SdwanProject
  } from '@/api/sdwan'

  defineOptions({ name: 'SdwanProject' })

  const loading = ref(false)
  const submitting = ref(false)
  const rows = ref<SdwanProject[]>([])
  const keyword = ref('')
  const statusFilter = ref('')
  const page = ref(1)
  const pageSize = ref(20)
  const total = ref(0)

  const visible = ref(false)
  const editingId = ref('')
  const formRef = ref<FormInstance>()
  const form = reactive({
    code: '',
    name: '',
    customer: '',
    owner: '',
    contact: '',
    phone: '',
    location: '',
    description: '',
    status: 1,
    startedAt: undefined as string | undefined,
    endedAt: undefined as string | undefined
  })
  const rules: FormRules = {
    code: [{ required: true, message: '请输入项目编码', trigger: 'blur' }],
    name: [{ required: true, message: '请输入项目名称', trigger: 'blur' }]
  }

  const devicesVisible = ref(false)
  const devicesLoading = ref(false)
  const devices = ref<any[]>([])
  const currentProject = ref<SdwanProject | null>(null)

  const statusText = (s: string) =>
    ({ in_stock: '在库', reserved: '预留', shipped: '已出库', deployed: '已部署', returned: '已退回', scrapped: '已报废' })[s] || s
  const statusType = (s: string) =>
    s === 'deployed' ? 'success' : s === 'shipped' ? 'primary' : s === 'scrapped' ? 'danger' : 'info'
  const formatDate = (v?: string | null) => (v ? String(v).slice(0, 10) : '-')

  const load = async () => {
    loading.value = true
    try {
      const list = await fetchSdwanProjects({
        keyword: keyword.value || undefined,
        status: statusFilter.value || undefined
      })
      rows.value = list || []
      total.value = rows.value.length
    } finally {
      loading.value = false
    }
  }

  const openDialog = (row?: SdwanProject) => {
    editingId.value = row?.id || ''
    Object.assign(form, {
      code: row?.code || '',
      name: row?.name || '',
      customer: row?.customer || '',
      owner: row?.owner || '',
      contact: row?.contact || '',
      phone: row?.phone || '',
      location: row?.location || '',
      description: row?.description || '',
      status: row?.status ?? 1,
      startedAt: row?.startedAt || undefined,
      endedAt: row?.endedAt || undefined
    })
    visible.value = true
  }

  const submit = async () => {
    if (!formRef.value) return
    const valid = await formRef.value.validate()
    if (!valid) return
    submitting.value = true
    try {
      if (editingId.value) {
        await updateSdwanProject(editingId.value, { ...form })
      } else {
        await createSdwanProject({ ...form })
      }
      visible.value = false
      await load()
    } finally {
      submitting.value = false
    }
  }

  const remove = async (row: SdwanProject) => {
    await ElMessageBox.confirm(
      `确定删除项目「${row.name}」？若该项目下仍有设备将无法删除，可改为停用。`,
      '删除项目',
      { type: 'warning' }
    )
    try {
      await deleteSdwanProject(row.id)
      await load()
    } catch {
      // 错误提示由 http 层统一弹出（如「该项目下仍有设备」）
    }
  }

  const viewDevices = async (row: SdwanProject) => {
    currentProject.value = row
    devicesVisible.value = true
    devicesLoading.value = true
    try {
      const res = await fetchSdwanInventoryDevices({ projectId: row.id, page: 1, pageSize: 100 })
      devices.value = (res as any)?.records || (res as any)?.list || []
      if (!devices.value.length) ElMessage.info('该项目下暂无设备')
    } finally {
      devicesLoading.value = false
    }
  }

  onMounted(load)
</script>

<style scoped lang="scss">
  .stat-row {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
  }
</style>