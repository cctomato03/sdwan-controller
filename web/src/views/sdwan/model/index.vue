<!-- SDWAN 设备型号管理 -->
<template>
  <div class="sdwan-model-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader :loading="loading" @refresh="load">
        <template #left>
          <ElSpace wrap>
            <ElInput v-model="keyword" placeholder="搜索编码 / 名称 / 厂商" clearable class="!w-64" @keyup.enter="load" @clear="load" />
            <ElButton @click="load">查询</ElButton>
            <ElButton v-auth="'sdwan:model:create'" type="primary" @click="openDialog()">新增型号</ElButton>
          </ElSpace>
        </template>
      </ArtTableHeader>
      <ElTable :data="rows" v-loading="loading" border stripe>
        <ElTableColumn prop="code" label="型号编码" min-width="130" />
        <ElTableColumn prop="name" label="型号名称" min-width="160" />
        <ElTableColumn prop="vendor" label="厂商" min-width="120" />
        <ElTableColumn label="规格" min-width="220">
          <template #default="{ row }">
            {{ row.cpu || '-' }} / {{ row.memoryGb || 0 }}G 内存 / {{ row.storageGb || 0 }}G 存储
          </template>
        </ElTableColumn>
        <ElTableColumn prop="ports" label="网口" min-width="120" />
        <ElTableColumn prop="os" label="系统" width="120" />
        <ElTableColumn label="状态" width="90">
          <template #default="{ row }">
            <ElTag :type="row.status === 1 ? 'success' : 'info'" size="small">{{ row.status === 1 ? '启用' : '停用' }}</ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="150" fixed="right">
          <template #default="{ row }">
            <ElButton v-auth="'sdwan:model:update'" link type="primary" @click="openDialog(row)">编辑</ElButton>
            <ElButton v-auth="'sdwan:model:delete'" link type="danger" @click="remove(row)">删除</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <ElDialog v-model="visible" :title="editingId ? '编辑型号' : '新增型号'" width="640px" align-center destroy-on-close>
      <ElForm ref="formRef" :model="form" :rules="rules" label-width="100px">
        <ElRow :gutter="16">
          <ElCol :span="12"><ElFormItem label="型号编码" prop="code"><ElInput v-model.trim="form.code" placeholder="如 box-x86-8g" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="型号名称" prop="name"><ElInput v-model.trim="form.name" placeholder="如 分支终端 8G" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="厂商"><ElInput v-model.trim="form.vendor" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="CPU"><ElInput v-model.trim="form.cpu" placeholder="如 4C" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="内存 (GB)"><ElInputNumber v-model="form.memoryGb" :min="0" :max="4096" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="存储 (GB)"><ElInputNumber v-model="form.storageGb" :min="0" :max="100000" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="网口"><ElInput v-model.trim="form.ports" placeholder="如 2×GE + 1×4G" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="系统"><ElInput v-model.trim="form.os" placeholder="Ubuntu 22.04" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="固件版本"><ElInput v-model.trim="form.firmware" /></ElFormItem></ElCol>
          <ElCol :span="12"><ElFormItem label="状态"><ElRadioGroup v-model="form.status"><ElRadio :value="1">启用</ElRadio><ElRadio :value="0">停用</ElRadio></ElRadioGroup></ElFormItem></ElCol>
          <ElCol :span="24"><ElFormItem label="描述"><ElInput v-model.trim="form.description" type="textarea" :rows="2" /></ElFormItem></ElCol>
        </ElRow>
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
  import {
    fetchSdwanDeviceModels,
    createSdwanDeviceModel,
    updateSdwanDeviceModel,
    deleteSdwanDeviceModel,
    type SdwanDeviceModel
  } from '@/api/sdwan'

  const loading = ref(false)
  const submitting = ref(false)
  const rows = ref<SdwanDeviceModel[]>([])
  const keyword = ref('')
  const visible = ref(false)
  const editingId = ref('')
  const formRef = ref<FormInstance>()
  const form = reactive({
    code: '', name: '', vendor: '', cpu: '', memoryGb: 0, storageGb: 0,
    ports: '', os: 'Ubuntu 22.04', firmware: '', description: '', status: 1
  })
  const rules: FormRules = {
    code: [{ required: true, message: '请输入型号编码', trigger: 'blur' }],
    name: [{ required: true, message: '请输入型号名称', trigger: 'blur' }]
  }

  const load = async () => {
    loading.value = true
    try {
      rows.value = await fetchSdwanDeviceModels({ keyword: keyword.value || undefined })
    } finally {
      loading.value = false
    }
  }
  const openDialog = (row?: SdwanDeviceModel) => {
    editingId.value = row?.id || ''
    Object.assign(form, {
      code: row?.code || '', name: row?.name || '', vendor: row?.vendor || '', cpu: row?.cpu || '',
      memoryGb: row?.memoryGb || 0, storageGb: row?.storageGb || 0, ports: row?.ports || '',
      os: row?.os || 'Ubuntu 22.04', firmware: row?.firmware || '', description: row?.description || '',
      status: row?.status ?? 1
    })
    formRef.value?.clearValidate()
    visible.value = true
  }
  const submit = async () => {
    const ok = await formRef.value?.validate().catch(() => false)
    if (!ok) return
    submitting.value = true
    try {
      if (editingId.value) await updateSdwanDeviceModel(editingId.value, { ...form })
      else await createSdwanDeviceModel({ ...form })
      visible.value = false
      await load()
    } finally {
      submitting.value = false
    }
  }
  const remove = async (row: SdwanDeviceModel) => {
    try {
      await ElMessageBox.confirm(`确定删除型号「${row.name}」吗？`, '删除确认', { type: 'warning' })
    } catch { return }
    await deleteSdwanDeviceModel(row.id)
    ElMessage.success('已删除')
    await load()
  }

  onMounted(load)
</script>
