<!-- SDWAN 仓库与出入库流水 -->
<template>
  <div class="sdwan-warehouse-page art-full-height">
    <ElTabs v-model="tab" class="sdwan-tabs">
      <ElTabPane label="仓库" name="warehouses">
        <ElCard class="art-table-card">
          <ArtTableHeader :loading="loading" @refresh="load">
            <template #left>
              <ElSpace wrap>
                <ElInput v-model="keyword" placeholder="搜索编码 / 名称 / 位置" clearable class="!w-64" @keyup.enter="load" @clear="load" />
                <ElButton @click="load">查询</ElButton>
                <ElButton v-auth="'sdwan:warehouse:create'" type="primary" @click="openDialog()">新增仓库</ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>
          <ElTable :data="rows" v-loading="loading" border stripe>
            <ElTableColumn prop="code" label="仓库编码" min-width="120" />
            <ElTableColumn prop="name" label="仓库名称" min-width="160" />
            <ElTableColumn prop="location" label="位置" min-width="180" />
            <ElTableColumn prop="contact" label="联系人" width="120" />
            <ElTableColumn prop="phone" label="电话" width="140" />
            <ElTableColumn label="状态" width="90">
              <template #default="{ row }">
                <ElTag :type="row.status === 1 ? 'success' : 'info'" size="small">{{ row.status === 1 ? '启用' : '停用' }}</ElTag>
              </template>
            </ElTableColumn>
            <ElTableColumn label="操作" width="150" fixed="right">
              <template #default="{ row }">
                <ElButton v-auth="'sdwan:warehouse:update'" link type="primary" @click="openDialog(row)">编辑</ElButton>
                <ElButton v-auth="'sdwan:warehouse:delete'" link type="danger" @click="remove(row)">删除</ElButton>
              </template>
            </ElTableColumn>
          </ElTable>
        </ElCard>
      </ElTabPane>

      <ElTabPane label="出入库流水" name="movements">
        <ElCard class="art-table-card">
          <div class="mb-3 flex gap-2">
            <ElInput v-model="mvKeyword" placeholder="设备标识 / SN / 项目" clearable class="!w-64" @keyup.enter="loadMovements" />
            <ElButton type="primary" @click="loadMovements">查询</ElButton>
          </div>
          <ElTable :data="movements" v-loading="mvLoading" border stripe>
            <ElTableColumn prop="kind" label="类型" width="110">
              <template #default="{ row }">{{ kindMap[row.kind] || row.kind }}</template>
            </ElTableColumn>
            <ElTableColumn prop="deviceId" label="设备标识" min-width="230" />
            <ElTableColumn prop="sn" label="序列号" min-width="120" />
            <ElTableColumn prop="project" label="项目" min-width="140" />
            <ElTableColumn prop="reason" label="说明" min-width="160" />
            <ElTableColumn label="时间" width="180">
              <template #default="{ row }">{{ formatTime(row.occurredAt) }}</template>
            </ElTableColumn>
          </ElTable>
          <ElPagination
            class="mt-3 justify-end"
            :current-page="mvPage"
            :page-size="mvPageSize"
            :total="mvTotal"
            layout="total, prev, pager, next"
            @current-change="(p: number) => { mvPage = p; loadMovements() }"
          />
        </ElCard>
      </ElTabPane>
    </ElTabs>

    <ElDialog v-model="visible" :title="editingId ? '编辑仓库' : '新增仓库'" width="560px" align-center destroy-on-close>
      <ElForm ref="formRef" :model="form" :rules="rules" label-width="100px">
        <ElFormItem label="仓库编码" prop="code"><ElInput v-model.trim="form.code" placeholder="如 sh-main" /></ElFormItem>
        <ElFormItem label="仓库名称" prop="name"><ElInput v-model.trim="form.name" /></ElFormItem>
        <ElFormItem label="位置"><ElInput v-model.trim="form.location" /></ElFormItem>
        <ElFormItem label="联系人"><ElInput v-model.trim="form.contact" /></ElFormItem>
        <ElFormItem label="电话"><ElInput v-model.trim="form.phone" /></ElFormItem>
        <ElFormItem label="状态"><ElRadioGroup v-model="form.status"><ElRadio :value="1">启用</ElRadio><ElRadio :value="0">停用</ElRadio></ElRadioGroup></ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="visible = false">取消</ElButton>
        <ElButton type="primary" :loading="submitting" @click="submit">保存</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'
  import {
    fetchSdwanWarehouses,
    createSdwanWarehouse,
    updateSdwanWarehouse,
    deleteSdwanWarehouse,
    fetchSdwanStockMovements,
    type SdwanWarehouse
  } from '@/api/sdwan'

  const kindMap: Record<string, string> = {
    inbound: '入库', outbound: '出库', transfer: '调拨', return: '退回', scrap: '报废', deploy: '部署'
  }
  const tab = ref('warehouses')
  const loading = ref(false)
  const submitting = ref(false)
  const rows = ref<SdwanWarehouse[]>([])
  const keyword = ref('')
  const visible = ref(false)
  const editingId = ref('')
  const formRef = ref<FormInstance>()
  const form = reactive({ code: '', name: '', location: '', contact: '', phone: '', status: 1 })
  const rules: FormRules = {
    code: [{ required: true, message: '请输入仓库编码', trigger: 'blur' }],
    name: [{ required: true, message: '请输入仓库名称', trigger: 'blur' }]
  }

  const movements = ref<any[]>([])
  const mvLoading = ref(false)
  const mvKeyword = ref('')
  const mvPage = ref(1)
  const mvPageSize = 20
  const mvTotal = ref(0)

  const load = async () => {
    loading.value = true
    try { rows.value = await fetchSdwanWarehouses({ keyword: keyword.value || undefined }) }
    finally { loading.value = false }
  }
  const loadMovements = async () => {
    mvLoading.value = true
    try {
      const res = await fetchSdwanStockMovements({ keyword: mvKeyword.value || undefined, page: mvPage.value, pageSize: mvPageSize })
      movements.value = res.records
      mvTotal.value = res.total
    } finally { mvLoading.value = false }
  }
  watch(tab, (v) => { if (v === 'movements') loadMovements() })

  const openDialog = (row?: SdwanWarehouse) => {
    editingId.value = row?.id || ''
    Object.assign(form, { code: row?.code || '', name: row?.name || '', location: row?.location || '', contact: row?.contact || '', phone: row?.phone || '', status: row?.status ?? 1 })
    formRef.value?.clearValidate()
    visible.value = true
  }
  const submit = async () => {
    const ok = await formRef.value?.validate().catch(() => false)
    if (!ok) return
    submitting.value = true
    try {
      if (editingId.value) await updateSdwanWarehouse(editingId.value, { ...form })
      else await createSdwanWarehouse({ ...form })
      visible.value = false
      await load()
    } finally { submitting.value = false }
  }
  const remove = async (row: SdwanWarehouse) => {
    try { await ElMessageBox.confirm(`确定删除仓库「${row.name}」吗？`, '删除确认', { type: 'warning' }) } catch { return }
    await deleteSdwanWarehouse(row.id)
    ElMessage.success('已删除')
    await load()
  }

  onMounted(load)
</script>
