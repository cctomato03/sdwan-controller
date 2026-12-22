<!-- SDWAN 子网管理（按虚拟网络查看） -->
<template>
  <div class="sdwan-subnet-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader v-model:columns="columnChecks" :loading="loading" @refresh="loadSubnets">
        <template #left>
          <ElSpace wrap>
            <ElSelect
              v-model="networkId"
              placeholder="请选择虚拟网络"
              filterable
              class="!w-64"
              @change="handleNetworkChange"
            >
              <ElOption
                v-for="item in networks"
                :key="item.id"
                :label="`${item.name}（${item.code}）`"
                :value="item.id"
              />
            </ElSelect>
            <ElInput
              v-model="keyword"
              placeholder="搜索子网名称 / CIDR"
              clearable
              class="!w-56"
              @keyup.enter="handleSearch"
              @clear="handleSearch"
            />
            <ElButton @click="handleSearch">查询</ElButton>
            <ElButton v-auth="'sdwan:subnet:create'" type="primary" :disabled="!networkId" @click="openDialog('add', null)" v-ripple>
              新增子网
            </ElButton>
          </ElSpace>
        </template>
      </ArtTableHeader>

      <ArtTable
        :loading="loading"
        :columns="columns"
        :data="pagedSubnets"
        :pagination="pagination"
        @pagination:size-change="handleSizeChange"
        @pagination:current-change="handleCurrentChange"
      />
    </ElCard>

    <ElDialog
      v-model="dialogVisible"
      :title="dialogType === 'add' ? '新增子网' : '编辑子网'"
      width="640px"
      align-center
      destroy-on-close
    >
      <ElForm ref="formRef" :model="form" :rules="rules" label-width="100px">
        <ElRow :gutter="16">
          <ElCol :span="12">
            <ElFormItem label="子网名称" prop="name">
              <ElInput v-model.trim="form.name" placeholder="如：办公网段" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="CIDR" prop="cidr">
              <ElInput v-model.trim="form.cidr" placeholder="如：10.20.1.0/24" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="网关">
              <ElInput v-model.trim="form.gateway" placeholder="如：10.20.1.1" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="VLAN">
              <ElInputNumber v-model="form.vlan" :min="0" :max="4095" controls-position="right" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="子网类型">
              <ElSelect v-model="form.kind" class="w-full">
                <ElOption label="虚拟子网" value="virtual" />
                <ElOption label="本地子网" value="local" />
                <ElOption label="会话子网" value="session" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="DNS">
              <ElInput v-model.trim="form.dns" placeholder="多个用逗号分隔" />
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
            <ElFormItem label="选项">
              <ElCheckbox v-model="form.allowInet">允许访问互联网</ElCheckbox>
              <ElCheckbox v-model="form.published">对外发布</ElCheckbox>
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
  </div>
</template>

<script setup lang="ts">
  import ArtButtonMore from '@/components/core/forms/art-button-more/index.vue'
  import type { ButtonMoreItem } from '@/components/core/forms/art-button-more/index.vue'
  import { useTableColumns } from '@/hooks/core/useTableColumns'
  import {
    fetchSdwanNetworks,
    fetchSdwanSubnets,
    createSdwanSubnet,
    updateSdwanSubnet,
    deleteSdwanSubnet,
    type SdwanNetwork,
    type SdwanSubnet
  } from '@/api/sdwan'
  import { ElTag, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanSubnet' })

  const route = useRoute()
  const networks = ref<SdwanNetwork[]>([])
  const networkId = ref<string>((route.query.networkId as string) || '')
  const subnets = ref<SdwanSubnet[]>([])
  const keyword = ref('')
  const appliedKeyword = ref('')
  const loading = ref(false)
  const pagination = reactive({ current: 1, size: 10, total: 0 })

  const dialogVisible = ref(false)
  const dialogType = ref<'add' | 'edit'>('add')
  const editingId = ref<string | null>(null)
  const submitting = ref(false)
  const formRef = ref<FormInstance>()

  const form = reactive({
    name: '',
    cidr: '',
    gateway: '',
    vlan: 0,
    kind: 'virtual',
    allowInet: false,
    dns: '',
    status: 1,
    published: false,
    remark: ''
  })

  const rules: FormRules = {
    name: [{ required: true, message: '请输入子网名称', trigger: 'blur' }],
    cidr: [{ required: true, message: '请输入 CIDR', trigger: 'blur' }]
  }

  const kindText: Record<string, string> = {
    virtual: '虚拟子网',
    local: '本地子网',
    session: '会话子网'
  }

  const filteredSubnets = computed(() => {
    const kw = appliedKeyword.value.trim().toLowerCase()
    if (!kw) return subnets.value
    return subnets.value.filter(
      (item) =>
        (item.name || '').toLowerCase().includes(kw) ||
        (item.cidr || '').toLowerCase().includes(kw) ||
        (item.gateway || '').toLowerCase().includes(kw)
    )
  })

  const pagedSubnets = computed(() => {
    const start = (pagination.current - 1) * pagination.size
    return filteredSubnets.value.slice(start, start + pagination.size)
  })

  watch(
    filteredSubnets,
    (list) => {
      pagination.total = list.length
      const maxPage = Math.max(1, Math.ceil(list.length / pagination.size))
      if (pagination.current > maxPage) pagination.current = maxPage
    },
    { immediate: true }
  )

  const { columns, columnChecks } = useTableColumns<SdwanSubnet>(() => [
    { type: 'index', width: 60, label: '序号' },
    { prop: 'name', label: '子网名称', minWidth: 140 },
    { prop: 'cidr', label: 'CIDR', minWidth: 150 },
    { prop: 'gateway', label: '网关', minWidth: 130 },
    { prop: 'vlan', label: 'VLAN', width: 80 },
    {
      prop: 'kind',
      label: '类型',
      width: 100,
      formatter: (row: SdwanSubnet) => kindText[row.kind || ''] || row.kind || '-'
    },
    {
      prop: 'allowInet',
      label: '互联网',
      width: 90,
      formatter: (row: SdwanSubnet) => (row.allowInet ? '允许' : '禁止')
    },
    { prop: 'dns', label: 'DNS', minWidth: 140, showOverflowTooltip: true },
    {
      prop: 'published',
      label: '发布',
      width: 80,
      formatter: (row: SdwanSubnet) => (row.published ? '是' : '否')
    },
    {
      prop: 'status',
      label: '状态',
      width: 90,
      formatter: (row: SdwanSubnet) =>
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
      visible: false,
      formatter: (row: SdwanSubnet) => formatTime(row.createTime)
    },
    {
      prop: 'operation',
      label: '操作',
      width: 90,
      fixed: 'right',
      formatter: (row: SdwanSubnet) =>
        h(ArtButtonMore, {
          list: [
            {
              key: 'edit',
              label: '编辑子网',
              icon: 'ri:edit-2-line',
              auth: 'sdwan:subnet:update'
            },
            {
              key: 'delete',
              label: '删除子网',
              icon: 'ri:delete-bin-4-line',
              color: '#f56c6c',
              auth: 'sdwan:subnet:delete'
            }
          ],
          onClick: (item: ButtonMoreItem) =>
            item.key === 'edit' ? openDialog('edit', row) : handleDelete(row)
        })
    }
  ])

  const loadNetworks = async () => {
    const res = await fetchSdwanNetworks({ current: 1, size: 200 })
    networks.value = res.records
    if (!networkId.value && networks.value.length > 0) {
      networkId.value = networks.value[0].id
    }
  }

  const loadSubnets = async () => {
    if (!networkId.value) {
      subnets.value = []
      return
    }
    loading.value = true
    try {
      subnets.value = await fetchSdwanSubnets(networkId.value)
      pagination.current = 1
    } finally {
      loading.value = false
    }
  }

  const handleNetworkChange = async () => {
    keyword.value = ''
    appliedKeyword.value = ''
    pagination.current = 1
    await loadSubnets()
  }

  const handleSearch = () => {
    appliedKeyword.value = keyword.value
    pagination.current = 1
  }

  const handleSizeChange = (size: number) => {
    pagination.size = size
    pagination.current = 1
  }

  const handleCurrentChange = (page: number) => {
    pagination.current = page
  }

  const openDialog = (type: 'add' | 'edit', row: SdwanSubnet | null) => {
    dialogType.value = type
    editingId.value = row?.id ?? null
    formRef.value?.clearValidate()
    Object.assign(form, {
      name: row?.name ?? '',
      cidr: row?.cidr ?? '',
      gateway: row?.gateway ?? '',
      vlan: row?.vlan ?? 0,
      kind: row?.kind ?? 'virtual',
      allowInet: row?.allowInet ?? false,
      dns: row?.dns ?? '',
      status: row?.status ?? 1,
      published: row?.published ?? false,
      remark: row?.remark ?? ''
    })
    dialogVisible.value = true
  }

  const handleSubmit = async () => {
    if (!formRef.value || !networkId.value) return
    const valid = await formRef.value.validate().catch(() => false)
    if (!valid) return
    submitting.value = true
    try {
      if (dialogType.value === 'add') {
        await createSdwanSubnet(networkId.value, { ...form })
      } else if (editingId.value) {
        await updateSdwanSubnet(networkId.value, editingId.value, { ...form })
      }
      dialogVisible.value = false
      await loadSubnets()
    } finally {
      submitting.value = false
    }
  }

  const handleDelete = async (row: SdwanSubnet) => {
    if (!networkId.value) return
    try {
      await ElMessageBox.confirm(`确定删除子网「${row.name}」吗？`, '删除确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanSubnet(networkId.value, row.id)
    await loadSubnets()
  }

  onMounted(async () => {
    await loadNetworks()
    await loadSubnets()
  })
</script>
