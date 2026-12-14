<!-- SDWAN 多级控制器与 HA -->
<template>
  <div class="sdwan-ha-page art-full-height">
    <ElTabs v-model="activeTab" class="sdwan-tabs">
      <ElTabPane label="区域" name="regions">
        <ElCard class="art-table-card">
          <ArtTableHeader v-model:columns="regionColumnChecks" :loading="regionLoading" @refresh="regionRefreshData">
            <template #left>
              <ElSpace wrap>
                <ElInput
                  v-model="regionForm.keyword"
                  placeholder="搜索名称 / 编码"
                  clearable
                  class="!w-52"
                  @keyup.enter="searchRegions"
                  @clear="searchRegions"
                />
                <ElSelect v-model="regionForm.level" placeholder="全部层级" clearable class="!w-28" @change="searchRegions">
                  <ElOption label="一级" :value="1" />
                  <ElOption label="二级" :value="2" />
                  <ElOption label="三级" :value="3" />
                </ElSelect>
                <ElSelect v-model="regionForm.status" placeholder="全部状态" clearable class="!w-28" @change="searchRegions">
                  <ElOption label="启用" :value="1" />
                  <ElOption label="停用" :value="0" />
                </ElSelect>
                <ElButton type="primary" @click="searchRegions">查询</ElButton>
                <ElButton @click="resetRegions">重置</ElButton>
                <ElButton v-auth="'sdwan:ha:update'" type="primary" @click="openRegionDialog()">新增区域</ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>

          <ArtTable
            :loading="regionLoading"
            :columns="regionColumns"
            :data="regionData"
            :pagination="regionPagination"
            @pagination:size-change="regionHandleSizeChange"
            @pagination:current-change="regionHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <ElTabPane label="控制器对等体" name="peers">
        <ElCard class="art-table-card">
          <ArtTableHeader v-model:columns="peerColumnChecks" :loading="peerLoading" @refresh="peerRefreshData">
            <template #left>
              <ElSpace wrap>
                <ElInput
                  v-model="peerForm.keyword"
                  placeholder="搜索名称 / 地址"
                  clearable
                  class="!w-52"
                  @keyup.enter="searchPeers"
                  @clear="searchPeers"
                />
                <ElInput v-model="peerForm.regionId" placeholder="区域 ID" clearable class="!w-44" @keyup.enter="searchPeers" />
                <ElSelect v-model="peerForm.role" placeholder="全部角色" clearable class="!w-28" @change="searchPeers">
                  <ElOption label="上级" value="parent" />
                  <ElOption label="对等" value="peer" />
                  <ElOption label="下级" value="child" />
                </ElSelect>
                <ElSelect v-model="peerForm.status" placeholder="全部状态" clearable class="!w-28" @change="searchPeers">
                  <ElOption label="启用" :value="1" />
                  <ElOption label="停用" :value="0" />
                </ElSelect>
                <ElButton type="primary" @click="searchPeers">查询</ElButton>
                <ElButton @click="resetPeers">重置</ElButton>
                <ElButton v-auth="'sdwan:ha:update'" type="primary" @click="openPeerDialog()">新增对等体</ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>

          <ArtTable
            :loading="peerLoading"
            :columns="peerColumns"
            :data="peerData"
            :pagination="peerPagination"
            @pagination:size-change="peerHandleSizeChange"
            @pagination:current-change="peerHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <ElTabPane label="领导租约" name="leases">
        <ElCard class="art-table-card">
          <ArtTableHeader v-model:columns="leaseColumnChecks" :loading="leaseLoading" @refresh="leaseRefreshData">
            <template #left>
              <ElSpace wrap>
                <ElInput v-model="leaseForm.regionId" placeholder="区域 ID" clearable class="!w-44" @keyup.enter="searchLeases" />
                <ElSelect v-model="leaseForm.status" placeholder="全部状态" clearable class="!w-32" @change="searchLeases">
                  <ElOption label="持有中" value="active" />
                  <ElOption label="已过期" value="expired" />
                  <ElOption label="已释放" value="released" />
                  <ElOption label="无租约" value="none" />
                </ElSelect>
                <ElButton type="primary" @click="searchLeases">查询</ElButton>
                <ElButton @click="resetLeases">重置</ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>

          <ArtTable
            :loading="leaseLoading"
            :columns="leaseColumns"
            :data="leaseData"
            :pagination="leasePagination"
            @pagination:size-change="leaseHandleSizeChange"
            @pagination:current-change="leaseHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <ElTabPane label="业务迁移" name="migrations">
        <ElCard class="art-table-card">
          <ElForm inline class="mb-3">
            <ElFormItem label="网络 ID">
              <ElInput v-model.trim="migrationForm.networkId" placeholder="虚拟网络 ID" class="!w-52" />
            </ElFormItem>
            <ElFormItem label="源节点 ID">
              <ElInput v-model.trim="migrationForm.nodeId" placeholder="被迁移节点" class="!w-52" />
            </ElFormItem>
            <ElFormItem label="目标节点 ID">
              <ElInput v-model.trim="migrationForm.toNodeId" placeholder="接管节点（需已入网）" class="!w-52" />
            </ElFormItem>
            <ElFormItem>
              <ElButton type="primary" :loading="migrationLoading" @click="submitMigration">创建迁移</ElButton>
              <ElButton class="ml-2" @click="loadMigrations">刷新</ElButton>
            </ElFormItem>
          </ElForm>
          <ElAlert
            title="迁移会把源节点在该网络的虚拟 IP/角色/证书能力交给目标节点：源实例离网、目标实例上线，校验通过后完成；失败可回切。"
            type="info"
            :closable="false"
            show-icon
            class="mb-3"
          />
          <ElTable :data="migrationRows" border size="small" max-height="420">
            <ElTableColumn prop="networkId" label="网络 ID" min-width="180" />
            <ElTableColumn prop="fromNodeId" label="源节点" min-width="180" />
            <ElTableColumn prop="toNodeId" label="目标节点" min-width="180" />
            <ElTableColumn prop="status" label="状态" width="110" />
            <ElTableColumn prop="step" label="阶段" width="110" />
            <ElTableColumn prop="error" label="说明" min-width="180" show-overflow-tooltip />
            <ElTableColumn label="操作" width="160">
              <template #default="{ row }">
                <ElButton
                  v-if="row.status === 'running' || row.status === 'verifying'"
                  link
                  type="primary"
                  @click="handleVerifyMigration(row)"
                >校验</ElButton>
                <ElButton
                  v-if="row.status !== 'rolledback'"
                  link
                  type="warning"
                  @click="handleRollbackMigration(row)"
                >回切</ElButton>
              </template>
            </ElTableColumn>
          </ElTable>
        </ElCard>
      </ElTabPane>
    </ElTabs>

    <!-- 区域表单 -->
    <ElDialog
      v-model="regionDialogVisible"
      :title="regionEditingId ? '编辑区域' : '新增区域'"
      width="600px"
      align-center
      destroy-on-close
    >
      <ElForm ref="regionFormRef" :model="regionEdit" :rules="regionRules" label-width="100px">
        <ElFormItem label="上级区域">
          <ElInput v-model.trim="regionEdit.parentId" placeholder="留空表示无上级" />
        </ElFormItem>
        <ElFormItem label="区域名称" prop="name">
          <ElInput v-model.trim="regionEdit.name" placeholder="请输入区域名称" maxlength="128" />
        </ElFormItem>
        <ElFormItem label="区域编码" prop="code">
          <ElInput v-model.trim="regionEdit.code" placeholder="请输入区域编码" maxlength="64" />
        </ElFormItem>
        <ElFormItem label="层级" prop="level">
          <ElSelect v-model="regionEdit.level" class="!w-full">
            <ElOption label="一级" :value="1" />
            <ElOption label="二级" :value="2" />
            <ElOption label="三级" :value="3" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="对外地址">
          <ElInput v-model.trim="regionEdit.publicUrl" placeholder="例如 https://ctrl.example.com" maxlength="255" />
        </ElFormItem>
        <ElFormItem label="控制器地址">
          <ElInput v-model.trim="regionEdit.controller" placeholder="控制器服务地址" maxlength="255" />
        </ElFormItem>
        <ElFormItem label="状态">
          <ElRadioGroup v-model="regionEdit.status">
            <ElRadio :value="1">启用</ElRadio>
            <ElRadio :value="0">停用</ElRadio>
          </ElRadioGroup>
        </ElFormItem>
        <ElFormItem label="备注">
          <ElInput v-model="regionEdit.remark" type="textarea" :rows="2" maxlength="255" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="regionDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="regionSubmitting" @click="submitRegion">保存</ElButton>
      </template>
    </ElDialog>

    <!-- 对等体表单 -->
    <ElDialog
      v-model="peerDialogVisible"
      :title="peerEditingId ? '编辑控制器对等体' : '新增控制器对等体'"
      width="600px"
      align-center
      destroy-on-close
    >
      <ElForm ref="peerFormRef" :model="peerEdit" :rules="peerRules" label-width="100px">
        <ElFormItem label="区域 ID" prop="regionId">
          <ElInput v-model.trim="peerEdit.regionId" placeholder="所属区域 ID" />
        </ElFormItem>
        <ElFormItem label="名称" prop="name">
          <ElInput v-model.trim="peerEdit.name" placeholder="请输入对等体名称" maxlength="128" />
        </ElFormItem>
        <ElFormItem label="地址" prop="url">
          <ElInput v-model.trim="peerEdit.url" placeholder="例如 https://peer.example.com" maxlength="255" />
        </ElFormItem>
        <ElFormItem label="角色" prop="role">
          <ElSelect v-model="peerEdit.role" class="!w-full">
            <ElOption label="上级" value="parent" />
            <ElOption label="对等" value="peer" />
            <ElOption label="下级" value="child" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="同步令牌">
          <ElInput v-model.trim="peerEdit.syncToken" placeholder="留空表示不修改/不设置" maxlength="256" show-password />
        </ElFormItem>
        <ElFormItem label="状态">
          <ElRadioGroup v-model="peerEdit.status">
            <ElRadio :value="1">启用</ElRadio>
            <ElRadio :value="0">停用</ElRadio>
          </ElRadioGroup>
        </ElFormItem>
        <ElFormItem label="备注">
          <ElInput v-model="peerEdit.remark" type="textarea" :rows="2" maxlength="255" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="peerDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="peerSubmitting" @click="submitPeer">保存</ElButton>
      </template>
    </ElDialog>

    <!-- 同步版本 -->
    <ElDialog v-model="syncVisible" title="上报同步版本" width="420px" align-center destroy-on-close>
      <ElForm label-width="90px">
        <ElFormItem label="对等体">
          <ElInput :model-value="syncForm.name" disabled />
        </ElFormItem>
        <ElFormItem label="版本号">
          <ElInputNumber v-model="syncForm.version" :min="1" controls-position="right" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="syncVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="syncing" @click="submitSync">确定</ElButton>
      </template>
    </ElDialog>

    <!-- 租约详情 -->
    <ElDialog v-model="leaseDetailVisible" title="领导租约详情" width="600px" align-center destroy-on-close>
      <ElDescriptions v-if="leaseDetail" :column="2" border>
        <ElDescriptionsItem label="区域 ID">{{ leaseDetail.regionId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="区域编码">{{ leaseDetail.regionCode || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="区域名称">{{ leaseDetail.regionName || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="持有者">{{ leaseDetail.holder || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="状态">{{ leaseStatusText[leaseDetail.status || ''] || leaseDetail.status || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="是否领导">
          <ElTag :type="leaseDetail.leader ? 'success' : 'info'" size="small">
            {{ leaseDetail.leader ? '是' : '否' }}
          </ElTag>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="到期时间">{{ formatTime(leaseDetail.expiresAt) }}</ElDescriptionsItem>
        <ElDescriptionsItem label="续期时间">{{ formatTime(leaseDetail.renewedAt) }}</ElDescriptionsItem>
        <ElDescriptionsItem label="更新时间">{{ formatTime(leaseDetail.updatedAt) }}</ElDescriptionsItem>
      </ElDescriptions>
      <template #footer>
        <ElButton @click="leaseDetailVisible = false">关闭</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import ArtButtonMore from '@/components/core/forms/art-button-more/index.vue'
  import type { ButtonMoreItem } from '@/components/core/forms/art-button-more/index.vue'
  import { useTable } from '@/hooks/core/useTable'
  import {
    fetchSdwanRegions,
    createSdwanRegion,
    updateSdwanRegion,
    deleteSdwanRegion,
    fetchSdwanControllerPeers,
    createSdwanControllerPeer,
    updateSdwanControllerPeer,
    deleteSdwanControllerPeer,
    syncSdwanControllerPeer,
    fetchSdwanHALeases,
    fetchSdwanMigrations,
    createSdwanMigration,
    verifySdwanMigration,
    rollbackSdwanMigration,
    type SdwanMigration,
    fetchSdwanHALease,
    releaseSdwanHALease,
    type SdwanRegion,
    type SdwanRegionPayload,
    type SdwanControllerPeer,
    type SdwanControllerPeerPayload,
    type SdwanHALeaseView
  } from '@/api/sdwan'
  import { ElTag, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanHa' })

  const activeTab = ref('regions')

  // 业务迁移（指标 48）
  const migrationRows = ref<SdwanMigration[]>([])
  const migrationLoading = ref(false)
  const migrationForm = reactive({ networkId: '', nodeId: '', toNodeId: '' })
  const loadMigrations = async () => {
    migrationRows.value = await fetchSdwanMigrations()
  }
  const submitMigration = async () => {
    if (!migrationForm.networkId || !migrationForm.nodeId || !migrationForm.toNodeId) {
      ElMessage.warning('请填写网络、源节点与目标节点 ID')
      return
    }
    migrationLoading.value = true
    try {
      await createSdwanMigration({ ...migrationForm })
      await loadMigrations()
    } finally {
      migrationLoading.value = false
    }
  }
  const handleVerifyMigration = async (row: SdwanMigration) => {
    await verifySdwanMigration(row.id)
    await loadMigrations()
  }
  const handleRollbackMigration = async (row: SdwanMigration) => {
    try {
      await ElMessageBox.confirm('确认回切到源节点？', '回切确认', { type: 'warning' })
    } catch {
      return
    }
    await rollbackSdwanMigration(row.id)
    await loadMigrations()
  }
  watch(activeTab, (tab) => {
    if (tab === 'migrations') loadMigrations()
  })

  const regionStatusText: Record<number, string> = { 1: '启用', 0: '停用' }
  const peerRoleText: Record<string, string> = { parent: '上级', peer: '对等', child: '下级' }
  const leaseStatusText: Record<string, string> = {
    active: '持有中',
    expired: '已过期',
    released: '已释放',
    none: '无租约'
  }
  const leaseStatusTag: Record<string, string> = {
    active: 'success',
    expired: 'warning',
    released: 'info',
    none: 'info'
  }

  // -------------------------------------------------------------------------
  // 区域
  // -------------------------------------------------------------------------
  const regionForm = reactive<{ keyword: string; level: number | undefined; status: number | undefined }>({
    keyword: '',
    level: undefined,
    status: undefined
  })

  const {
    columns: regionColumns,
    columnChecks: regionColumnChecks,
    data: regionData,
    loading: regionLoading,
    pagination: regionPagination,
    getData: regionGetData,
    replaceSearchParams: regionReplaceSearch,
    resetSearchParams: regionResetSearch,
    handleSizeChange: regionHandleSizeChange,
    handleCurrentChange: regionHandleCurrentChange,
    refreshData: regionRefreshData,
    refreshCreate: regionRefreshCreate,
    refreshUpdate: regionRefreshUpdate,
    refreshRemove: regionRefreshRemove
  } = useTable({
    core: {
      apiFn: fetchSdwanRegions,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '区域名称', minWidth: 150 },
        { prop: 'code', label: '区域编码', minWidth: 120 },
        { prop: 'level', label: '层级', width: 80 },
        { prop: 'parentId', label: '上级区域', minWidth: 150 },
        { prop: 'publicUrl', label: '对外地址', minWidth: 200, showOverflowTooltip: true },
        { prop: 'controller', label: '控制器地址', minWidth: 180, showOverflowTooltip: true },
        {
          prop: 'status',
          label: '状态',
          width: 90,
          formatter: (row: SdwanRegion) =>
            h(
              ElTag,
              { type: row.status === 1 ? 'success' : 'info', size: 'small' },
              () => regionStatusText[row.status ?? -1] || '-'
            )
        },
        {
          prop: 'createTime',
          label: '创建时间',
          width: 170,
          formatter: (row: SdwanRegion) => formatTime(row.createTime)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanRegion) =>
            h(ArtButtonMore, {
              list: [
                { key: 'edit', label: '编辑', icon: 'ri:edit-line', auth: 'sdwan:ha:update' },
                {
                  key: 'delete',
                  label: '删除',
                  icon: 'ri:delete-bin-line',
                  color: '#f56c6c',
                  auth: 'sdwan:ha:update'
                }
              ],
              onClick: (item: ButtonMoreItem) => {
                if (item.key === 'edit') openRegionDialog(row)
                else handleDeleteRegion(row)
              }
            })
        }
      ]
    }
  })

  const searchRegions = () => {
    regionReplaceSearch({
      keyword: regionForm.keyword || undefined,
      level: regionForm.level,
      status: regionForm.status
    })
    regionGetData()
  }

  const resetRegions = () => {
    Object.assign(regionForm, { keyword: '', level: undefined, status: undefined })
    regionResetSearch()
    regionGetData()
  }

  const regionDialogVisible = ref(false)
  const regionEditingId = ref('')
  const regionSubmitting = ref(false)
  const regionFormRef = ref<FormInstance>()
  const regionEdit = reactive({
    parentId: '',
    name: '',
    code: '',
    level: 1,
    publicUrl: '',
    controller: '',
    status: 1,
    remark: ''
  })
  const regionRules: FormRules = {
    name: [{ required: true, message: '请输入区域名称', trigger: 'blur' }],
    code: [{ required: true, message: '请输入区域编码', trigger: 'blur' }],
    level: [{ required: true, message: '请选择层级', trigger: 'change' }]
  }

  const openRegionDialog = (row?: SdwanRegion) => {
    regionFormRef.value?.clearValidate()
    regionEditingId.value = row?.id || ''
    Object.assign(regionEdit, {
      parentId: row?.parentId && row.parentId !== '0' ? row.parentId : '',
      name: row?.name || '',
      code: row?.code || '',
      level: row?.level || 1,
      publicUrl: row?.publicUrl || '',
      controller: row?.controller || '',
      status: row?.status ?? 1,
      remark: row?.remark || ''
    })
    regionDialogVisible.value = true
  }

  const submitRegion = async () => {
    if (!regionFormRef.value) return
    const valid = await regionFormRef.value.validate().catch(() => false)
    if (!valid) return
    regionSubmitting.value = true
    try {
      const payload: SdwanRegionPayload = {
        parentId: regionEdit.parentId || '0',
        name: regionEdit.name,
        code: regionEdit.code,
        level: regionEdit.level,
        publicUrl: regionEdit.publicUrl,
        controller: regionEdit.controller,
        status: regionEdit.status,
        remark: regionEdit.remark
      }
      if (regionEditingId.value) {
        await updateSdwanRegion(regionEditingId.value, payload)
        regionRefreshUpdate()
      } else {
        await createSdwanRegion(payload)
        regionRefreshCreate()
      }
      regionDialogVisible.value = false
    } finally {
      regionSubmitting.value = false
    }
  }

  const handleDeleteRegion = async (row: SdwanRegion) => {
    try {
      await ElMessageBox.confirm(`确定删除区域「${row.name}」吗？`, '删除确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanRegion(row.id)
    regionRefreshRemove()
  }

  // -------------------------------------------------------------------------
  // 控制器对等体
  // -------------------------------------------------------------------------
  const peerForm = reactive<{
    keyword: string
    regionId: string
    role: string | undefined
    status: number | undefined
  }>({
    keyword: '',
    regionId: '',
    role: undefined,
    status: undefined
  })

  const {
    columns: peerColumns,
    columnChecks: peerColumnChecks,
    data: peerData,
    loading: peerLoading,
    pagination: peerPagination,
    getData: peerGetData,
    replaceSearchParams: peerReplaceSearch,
    resetSearchParams: peerResetSearch,
    handleSizeChange: peerHandleSizeChange,
    handleCurrentChange: peerHandleCurrentChange,
    refreshData: peerRefreshData,
    refreshCreate: peerRefreshCreate,
    refreshUpdate: peerRefreshUpdate,
    refreshRemove: peerRefreshRemove
  } = useTable({
    core: {
      apiFn: fetchSdwanControllerPeers,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '名称', minWidth: 140 },
        { prop: 'regionId', label: '区域 ID', minWidth: 150 },
        { prop: 'url', label: '地址', minWidth: 200, showOverflowTooltip: true },
        {
          prop: 'role',
          label: '角色',
          width: 90,
          formatter: (row: SdwanControllerPeer) => peerRoleText[row.role || ''] || row.role || '-'
        },
        {
          prop: 'status',
          label: '状态',
          width: 90,
          formatter: (row: SdwanControllerPeer) =>
            h(
              ElTag,
              { type: row.status === 1 ? 'success' : 'info', size: 'small' },
              () => regionStatusText[row.status ?? -1] || '-'
            )
        },
        { prop: 'lastVersion', label: '同步版本', width: 100 },
        {
          prop: 'lastSyncAt',
          label: '最近同步',
          width: 170,
          formatter: (row: SdwanControllerPeer) => formatTime(row.lastSyncAt)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanControllerPeer) =>
            h(ArtButtonMore, {
              list: [
                { key: 'sync', label: '上报版本', icon: 'ri:refresh-line', auth: 'sdwan:ha:update' },
                { key: 'edit', label: '编辑', icon: 'ri:edit-line', auth: 'sdwan:ha:update' },
                {
                  key: 'delete',
                  label: '删除',
                  icon: 'ri:delete-bin-line',
                  color: '#f56c6c',
                  auth: 'sdwan:ha:update'
                }
              ],
              onClick: (item: ButtonMoreItem) => {
                if (item.key === 'sync') openSyncDialog(row)
                else if (item.key === 'edit') openPeerDialog(row)
                else handleDeletePeer(row)
              }
            })
        }
      ]
    }
  })

  const searchPeers = () => {
    peerReplaceSearch({
      keyword: peerForm.keyword || undefined,
      regionId: peerForm.regionId || undefined,
      role: peerForm.role || undefined,
      status: peerForm.status
    })
    peerGetData()
  }

  const resetPeers = () => {
    Object.assign(peerForm, { keyword: '', regionId: '', role: undefined, status: undefined })
    peerResetSearch()
    peerGetData()
  }

  const peerDialogVisible = ref(false)
  const peerEditingId = ref('')
  const peerSubmitting = ref(false)
  const peerFormRef = ref<FormInstance>()
  const peerEdit = reactive({
    regionId: '',
    name: '',
    url: '',
    role: 'peer',
    status: 1,
    syncToken: '',
    remark: ''
  })
  const peerRules: FormRules = {
    regionId: [{ required: true, message: '请输入区域 ID', trigger: 'blur' }],
    url: [{ required: true, message: '请输入对等体地址', trigger: 'blur' }]
  }

  const openPeerDialog = (row?: SdwanControllerPeer) => {
    peerFormRef.value?.clearValidate()
    peerEditingId.value = row?.id || ''
    Object.assign(peerEdit, {
      regionId: row?.regionId || '',
      name: row?.name || '',
      url: row?.url || '',
      role: row?.role || 'peer',
      status: row?.status ?? 1,
      syncToken: '',
      remark: row?.remark || ''
    })
    peerDialogVisible.value = true
  }

  const submitPeer = async () => {
    if (!peerFormRef.value) return
    const valid = await peerFormRef.value.validate().catch(() => false)
    if (!valid) return
    peerSubmitting.value = true
    try {
      const payload: SdwanControllerPeerPayload = {
        regionId: peerEdit.regionId,
        name: peerEdit.name,
        url: peerEdit.url,
        role: peerEdit.role,
        status: peerEdit.status,
        syncToken: peerEdit.syncToken || undefined,
        remark: peerEdit.remark
      }
      if (peerEditingId.value) {
        await updateSdwanControllerPeer(peerEditingId.value, payload)
        peerRefreshUpdate()
      } else {
        await createSdwanControllerPeer(payload)
        peerRefreshCreate()
      }
      peerDialogVisible.value = false
    } finally {
      peerSubmitting.value = false
    }
  }

  const handleDeletePeer = async (row: SdwanControllerPeer) => {
    try {
      await ElMessageBox.confirm(`确定删除对等体「${row.name || row.url}」吗？`, '删除确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanControllerPeer(row.id)
    peerRefreshRemove()
  }

  // 同步版本
  const syncVisible = ref(false)
  const syncing = ref(false)
  const syncForm = reactive({ id: '', name: '', version: 1 })

  const openSyncDialog = (row: SdwanControllerPeer) => {
    Object.assign(syncForm, {
      id: row.id,
      name: row.name || row.url || row.id,
      version: (row.lastVersion || 0) + 1
    })
    syncVisible.value = true
  }

  const submitSync = async () => {
    syncing.value = true
    try {
      await syncSdwanControllerPeer(syncForm.id, syncForm.version)
      syncVisible.value = false
      peerRefreshUpdate()
    } finally {
      syncing.value = false
    }
  }

  // -------------------------------------------------------------------------
  // 领导租约
  // -------------------------------------------------------------------------
  const leaseForm = reactive<{ regionId: string; status: string | undefined }>({
    regionId: '',
    status: undefined
  })

  const {
    columns: leaseColumns,
    columnChecks: leaseColumnChecks,
    data: leaseData,
    loading: leaseLoading,
    pagination: leasePagination,
    getData: leaseGetData,
    replaceSearchParams: leaseReplaceSearch,
    resetSearchParams: leaseResetSearch,
    handleSizeChange: leaseHandleSizeChange,
    handleCurrentChange: leaseHandleCurrentChange,
    refreshData: leaseRefreshData
  } = useTable({
    core: {
      apiFn: fetchSdwanHALeases,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'regionId', label: '区域 ID', minWidth: 150 },
        { prop: 'regionCode', label: '区域编码', minWidth: 120 },
        { prop: 'regionName', label: '区域名称', minWidth: 150 },
        { prop: 'holder', label: '持有者', minWidth: 180, showOverflowTooltip: true },
        {
          prop: 'status',
          label: '状态',
          width: 100,
          formatter: (row: SdwanHALeaseView) =>
            h(
              ElTag,
              { type: (leaseStatusTag[row.status || ''] || 'info') as any, size: 'small' },
              () => leaseStatusText[row.status || ''] || row.status || '-'
            )
        },
        {
          prop: 'leader',
          label: '领导',
          width: 80,
          formatter: (row: SdwanHALeaseView) => (row.leader ? '是' : '否')
        },
        {
          prop: 'expiresAt',
          label: '到期时间',
          width: 170,
          formatter: (row: SdwanHALeaseView) => formatTime(row.expiresAt)
        },
        {
          prop: 'renewedAt',
          label: '续期时间',
          width: 170,
          formatter: (row: SdwanHALeaseView) => formatTime(row.renewedAt)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanHALeaseView) =>
            h(ArtButtonMore, {
              list: [
                { key: 'detail', label: '查看详情', icon: 'ri:eye-line' },
                {
                  key: 'release',
                  label: '释放租约',
                  icon: 'ri:lock-unlock-line',
                  color: '#f56c6c',
                  auth: 'sdwan:ha:update',
                  disabled: row.status !== 'active'
                }
              ],
              onClick: (item: ButtonMoreItem) => {
                if (item.key === 'detail') openLeaseDetail(row)
                else handleReleaseLease(row)
              }
            })
        }
      ]
    }
  })

  const searchLeases = () => {
    leaseReplaceSearch({
      regionId: leaseForm.regionId || undefined,
      status: leaseForm.status || undefined
    })
    leaseGetData()
  }

  const resetLeases = () => {
    Object.assign(leaseForm, { regionId: '', status: undefined })
    leaseResetSearch()
    leaseGetData()
  }

  const leaseDetailVisible = ref(false)
  const leaseDetail = ref<SdwanHALeaseView | null>(null)

  const openLeaseDetail = async (row: SdwanHALeaseView) => {
    leaseDetail.value = await fetchSdwanHALease(row.regionId)
    leaseDetailVisible.value = true
  }

  const handleReleaseLease = async (row: SdwanHALeaseView) => {
    try {
      await ElMessageBox.confirm(`确定释放区域「${row.regionName || row.regionId}」的领导租约吗？`, '释放确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await releaseSdwanHALease(row.regionId)
    leaseRefreshData()
  }
</script>