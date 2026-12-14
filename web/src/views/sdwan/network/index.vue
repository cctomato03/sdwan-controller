<!-- SDWAN 虚拟网络管理 -->
<template>
  <div class="sdwan-network-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader v-model:columns="columnChecks" :loading="loading" @refresh="refreshData">
        <template #left>
          <ElSpace wrap>
            <ElButton v-auth="'sdwan:network:create'" @click="openDialog('add', null)" v-ripple>
              新增网络
            </ElButton>
          </ElSpace>
        </template>
      </ArtTableHeader>

      <div class="mb-3 flex flex-wrap items-center gap-3">
        <ElInput
          v-model="keyword"
          placeholder="搜索名称 / 编码 / CIDR"
          clearable
          class="!w-64"
          @keyup.enter="handleSearch"
          @clear="handleSearch"
        />
        <ElSelect v-model="status" placeholder="全部状态" clearable class="!w-32" @change="handleSearch">
          <ElOption label="启用" :value="1" />
          <ElOption label="停用" :value="0" />
        </ElSelect>
        <ElButton type="primary" @click="handleSearch">查询</ElButton>
        <ElButton @click="handleReset">重置</ElButton>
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

    <ElDialog
      v-model="dialogVisible"
      :title="dialogType === 'add' ? '新增虚拟网络' : '编辑虚拟网络'"
      width="720px"
      align-center
      destroy-on-close
    >
      <ElForm ref="formRef" :model="form" :rules="rules" label-width="100px">
        <ElRow :gutter="16">
          <ElCol :span="12">
            <ElFormItem label="网络名称" prop="name">
              <ElInput v-model.trim="form.name" placeholder="如：生产骨干网" maxlength="128" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="网络编码" prop="code">
              <ElInput v-model.trim="form.code" placeholder="如：prod-backbone" maxlength="64" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="网络类型" prop="kind">
              <ElSelect v-model="form.kind" class="w-full">
                <ElOption label="业务网络" value="business" />
                <ElOption label="采集网络" value="collection" />
                <ElOption label="模拟网络" value="simulation" />
                <ElOption label="评估网络" value="evaluation" />
                <ElOption label="会话网络" value="session" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="CIDR" prop="cidr">
              <ElInput v-model.trim="form.cidr" placeholder="如：10.20.0.0/16" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="安全域 ID">
              <ElInput v-model.trim="form.domainId" placeholder="留空为 0" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="CA ID">
              <ElInput v-model.trim="form.caId" placeholder="留空为 0" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="默认动作">
              <ElRadioGroup v-model="form.defaultAction">
                <ElRadio value="allow">允许</ElRadio>
                <ElRadio value="deny">拒绝</ElRadio>
              </ElRadioGroup>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="MTU">
              <ElInputNumber v-model="form.mtu" :min="0" :max="9000" controls-position="right" />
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
          <ElCol :span="12">
            <ElFormItem label="中继 / 灯塔">
              <ElCheckbox v-model="form.relayEnabled">启用中继</ElCheckbox>
              <ElCheckbox v-model="form.lighthouse">作为灯塔</ElCheckbox>
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="扩展选项">
              <ElInput v-model="form.options" type="textarea" :rows="2" placeholder="JSON 文本，可留空" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="备注">
              <ElInput v-model="form.remark" type="textarea" :rows="2" maxlength="200" />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
      <template #footer>
        <ElButton @click="dialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="submitting" @click="handleSubmit">提交</ElButton>
      </template>
    </ElDialog>

    <!-- 出口地址映射（指标 21） -->
    <ElDialog v-model="egressVisible" title="出口地址映射" width="760px" align-center destroy-on-close>
      <ElAlert
        title="目标网段流量经指定出口节点转发；出口节点地址必须在当前虚拟网络网段内。保存后自动下发到该网络所有节点。"
        type="info"
        :closable="false"
        show-icon
        class="mb-3"
      />
      <ElForm inline class="mb-3">
        <ElFormItem label="目标网段">
          <ElInput v-model.trim="egressForm.cidr" placeholder="如 0.0.0.0/0 或 203.0.113.0/24" class="!w-56" />
        </ElFormItem>
        <ElFormItem label="出口节点 VIP">
          <ElInput v-model.trim="egressForm.nexthop" placeholder="如 10.88.0.5" class="!w-44" />
        </ElFormItem>
        <ElFormItem>
          <ElButton type="primary" :loading="egressLoading" @click="submitEgress">添加</ElButton>
        </ElFormItem>
      </ElForm>
      <ElTable :data="egressList" border size="small" max-height="320">
        <ElTableColumn prop="cidr" label="目标网段" min-width="160" />
        <ElTableColumn prop="nexthop" label="出口节点" min-width="140" />
        <ElTableColumn prop="metric" label="优先级" width="90" />
        <ElTableColumn prop="status" label="状态" width="90" />
        <ElTableColumn label="操作" width="90">
          <template #default="{ row }">
            <ElButton link type="danger" @click="removeEgress(row)">删除</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
      <template #footer>
        <ElButton @click="egressVisible = false">关闭</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import ArtButtonMore from '@/components/core/forms/art-button-more/index.vue'
  import type { ButtonMoreItem } from '@/components/core/forms/art-button-more/index.vue'
  import { useTable } from '@/hooks/core/useTable'
  import {
    fetchSdwanNetworks,
    fetchSdwanEgressRoutes,
    createSdwanEgressRoute,
    deleteSdwanEgressRoute,
    type SdwanEgressRoute,
    createSdwanNetwork,
    updateSdwanNetwork,
    deleteSdwanNetwork,
    type SdwanNetwork
  } from '@/api/sdwan'
  import { ElTag, ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanNetwork' })

  const keyword = ref('')
  const status = ref<number | undefined>(undefined)
  const dialogVisible = ref(false)
  const dialogType = ref<'add' | 'edit'>('add')
  const editingId = ref<string | null>(null)
  const submitting = ref(false)
  const formRef = ref<FormInstance>()

  const form = reactive({
    name: '',
    code: '',
    kind: 'business',
    cidr: '',
    domainId: '',
    caId: '',
    defaultAction: 'deny',
    relayEnabled: false,
    lighthouse: false,
    mtu: 1400,
    status: 1,
    options: '',
    remark: ''
  })

  const rules: FormRules = {
    name: [{ required: true, message: '请输入网络名称', trigger: 'blur' }],
    code: [{ required: true, message: '请输入网络编码', trigger: 'blur' }],
    cidr: [{ required: true, message: '请输入 CIDR', trigger: 'blur' }]
  }

  const kindText: Record<string, string> = {
    business: '业务网络',
    collection: '采集网络',
    simulation: '模拟网络',
    evaluation: '评估网络',
    session: '会话网络'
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
    refreshData,
    refreshCreate,
    refreshUpdate,
    refreshRemove
  } = useTable({
    core: {
      apiFn: fetchSdwanNetworks,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '网络名称', minWidth: 160 },
        { prop: 'code', label: '编码', minWidth: 140 },
        {
          prop: 'kind',
          label: '类型',
          width: 110,
          formatter: (row: SdwanNetwork) =>
            h(ElTag, { size: 'small' }, () => kindText[row.kind || ''] || row.kind || '-')
        },
        { prop: 'cidr', label: 'CIDR', minWidth: 150 },
        {
          prop: 'defaultAction',
          label: '默认动作',
          width: 100,
          formatter: (row: SdwanNetwork) =>
            h(
              ElTag,
              { type: row.defaultAction === 'allow' ? 'success' : 'danger', size: 'small' },
              () => (row.defaultAction === 'allow' ? '允许' : '拒绝')
            )
        },
        {
          prop: 'relayEnabled',
          label: '中继',
          width: 80,
          formatter: (row: SdwanNetwork) => (row.relayEnabled ? '是' : '否')
        },
        {
          prop: 'lighthouse',
          label: '灯塔',
          width: 80,
          formatter: (row: SdwanNetwork) => (row.lighthouse ? '是' : '否')
        },
        { prop: 'mtu', label: 'MTU', width: 90 },
        {
          prop: 'status',
          label: '状态',
          width: 90,
          formatter: (row: SdwanNetwork) =>
            h(
              ElTag,
              { type: row.status === 1 ? 'success' : 'info', size: 'small' },
              () => (row.status === 1 ? '启用' : '停用')
            )
        },
        {
          prop: 'createTime',
          label: '创建时间',
          width: 170,
          formatter: (row: SdwanNetwork) => formatTime(row.createTime)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanNetwork) =>
            h(ArtButtonMore, {
              list: [
                {
                  key: 'edit',
                  label: '编辑网络',
                  icon: 'ri:edit-2-line',
                  auth: 'sdwan:network:update'
                },
                {
                  key: 'subnet',
                  label: '管理子网',
                  icon: 'ri:git-branch-line',
                  auth: 'sdwan:subnet:list'
                },
                {
                  key: 'egress',
                  label: '出口地址映射',
                  icon: 'ri:route-line',
                  auth: 'sdwan:network:update'
                },
                {
                  key: 'delete',
                  label: '删除网络',
                  icon: 'ri:delete-bin-4-line',
                  color: '#f56c6c',
                  auth: 'sdwan:network:delete'
                }
              ],
              onClick: (item: ButtonMoreItem) => {
                if (item.key === 'edit') openDialog('edit', row)
                else if (item.key === 'subnet') manageSubnets(row)
                else if (item.key === 'egress') openEgress(row)
                else handleDelete(row)
              }
            })
        }
      ]
    }
  })

  const handleSearch = () => {
    replaceSearchParams({
      keyword: keyword.value || undefined,
      status: status.value
    })
    getData()
  }

  const handleReset = () => {
    keyword.value = ''
    status.value = undefined
    resetSearchParams()
    getData()
  }

  const openDialog = (type: 'add' | 'edit', row: SdwanNetwork | null) => {
    dialogType.value = type
    editingId.value = row?.id ?? null
    formRef.value?.clearValidate()
    Object.assign(form, {
      name: row?.name ?? '',
      code: row?.code ?? '',
      kind: row?.kind ?? 'business',
      cidr: row?.cidr ?? '',
      domainId: row?.domainId ?? '',
      caId: row?.caId ?? '',
      defaultAction: row?.defaultAction ?? 'deny',
      relayEnabled: row?.relayEnabled ?? false,
      lighthouse: row?.lighthouse ?? false,
      mtu: row?.mtu ?? 1400,
      status: row?.status ?? 1,
      options: row?.options ?? '',
      remark: row?.remark ?? ''
    })
    dialogVisible.value = true
  }

  const handleSubmit = async () => {
    if (!formRef.value) return
    const valid = await formRef.value.validate().catch(() => false)
    if (!valid) return
    submitting.value = true
    try {
      const payload = {
        ...form,
        domainId: form.domainId || '0',
        caId: form.caId || '0'
      }
      if (dialogType.value === 'add') {
        await createSdwanNetwork(payload)
        refreshCreate()
      } else if (editingId.value) {
        await updateSdwanNetwork(editingId.value, payload)
        refreshUpdate()
      }
      dialogVisible.value = false
    } finally {
      submitting.value = false
    }
  }

  const handleDelete = async (row: SdwanNetwork) => {
    try {
      await ElMessageBox.confirm(`确定删除虚拟网络「${row.name}」吗？`, '删除确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanNetwork(row.id)
    refreshRemove()
  }

  // 出口地址映射（指标 21）
  const egressVisible = ref(false)
  const egressLoading = ref(false)
  const egressNetworkId = ref('')
  const egressList = ref<SdwanEgressRoute[]>([])
  const egressForm = reactive({ cidr: '', nexthop: '' })

  const loadEgress = async () => {
    if (!egressNetworkId.value) return
    egressList.value = await fetchSdwanEgressRoutes(egressNetworkId.value)
  }
  const openEgress = async (row: SdwanNetwork) => {
    egressNetworkId.value = row.id
    egressForm.cidr = ''
    egressForm.nexthop = ''
    egressVisible.value = true
    await loadEgress()
  }
  const submitEgress = async () => {
    if (!egressForm.cidr || !egressForm.nexthop) {
      ElMessage.warning('请填写目标网段与出口节点 VIP')
      return
    }
    egressLoading.value = true
    try {
      await createSdwanEgressRoute(egressNetworkId.value, { ...egressForm })
      egressForm.cidr = ''
      egressForm.nexthop = ''
      await loadEgress()
    } finally {
      egressLoading.value = false
    }
  }
  const removeEgress = async (row: SdwanEgressRoute) => {
    await deleteSdwanEgressRoute(egressNetworkId.value, row.id)
    await loadEgress()
  }

  const router = useRouter()
  const manageSubnets = (row: SdwanNetwork) => {
    router.push({ path: '/sdwan/subnet', query: { networkId: row.id } })
  }
</script>
