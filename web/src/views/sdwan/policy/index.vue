<!-- SDWAN 安全策略：安全域 / 访问策略 / 临时授权 / 逃生授权 -->
<template>
  <div class="sdwan-policy-page art-full-height">
    <ElTabs v-model="activeTab" class="sdwan-tabs">
      <!-- 安全域 -->
      <ElTabPane label="安全域" name="domains">
        <ElCard class="art-table-card">
          <ArtTableHeader
            v-model:columns="domainColumnChecks"
            :loading="domainLoading"
            @refresh="domainRefreshData"
          >
            <template #left>
              <ElSpace wrap>
                <ElInput
                  v-model="domainKeyword"
                  placeholder="搜索名称 / 编码"
                  clearable
                  class="!w-56"
                  @keyup.enter="searchDomains"
                  @clear="searchDomains"
                />
                <ElButton type="primary" @click="searchDomains">查询</ElButton>
                <ElButton @click="resetDomains">重置</ElButton>
                <ElButton v-auth="'sdwan:policy:create'" type="primary" @click="openDomainDialog(null)" v-ripple>
                  新增安全域
                </ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>
          <ArtTable
            :loading="domainLoading"
            :columns="domainColumns"
            :data="domainData"
            :pagination="domainPagination"
            @pagination:size-change="domainHandleSizeChange"
            @pagination:current-change="domainHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <!-- 访问策略 -->
      <ElTabPane label="访问策略" name="policies">
        <ElCard class="art-table-card">
          <ArtTableHeader
            v-model:columns="policyColumnChecks"
            :loading="policyLoading"
            @refresh="policyRefreshData"
          >
            <template #left>
              <ElSpace wrap>
                <ElInput
                  v-model="policyKeyword"
                  placeholder="搜索策略名称 / 主题"
                  clearable
                  class="!w-56"
                  @keyup.enter="searchPolicies"
                  @clear="searchPolicies"
                />
                <ElSelect v-model="policyKind" placeholder="全部类型" clearable class="!w-32" @change="searchPolicies">
                  <ElOption label="ACL" value="acl" />
                  <ElOption label="安全域" value="domain" />
                  <ElOption label="ABAC" value="abac" />
                  <ElOption label="中继" value="relay" />
                  <ElOption label="路由" value="route" />
                  <ElOption label="NAT" value="nat" />
                </ElSelect>
                <ElSelect v-model="policyEnabled" placeholder="全部状态" clearable class="!w-32" @change="searchPolicies">
                  <ElOption label="启用" :value="1" />
                  <ElOption label="停用" :value="0" />
                </ElSelect>
                <ElButton type="primary" @click="searchPolicies">查询</ElButton>
                <ElButton @click="resetPolicies">重置</ElButton>
                <ElButton v-auth="'sdwan:policy:create'" type="primary" @click="openPolicyDialog(null)" v-ripple>
                  新增策略
                </ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>
          <ArtTable
            :loading="policyLoading"
            :columns="policyColumns"
            :data="policyData"
            :pagination="policyPagination"
            @pagination:size-change="policyHandleSizeChange"
            @pagination:current-change="policyHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <!-- 临时授权 -->
      <ElTabPane label="临时授权" name="tempGrants">
        <ElCard class="art-table-card">
          <ArtTableHeader
            v-model:columns="tempColumnChecks"
            :loading="tempLoading"
            @refresh="tempRefreshData"
          >
            <template #left>
              <ElSpace wrap>
                <ElInput v-model="tempNodeId" placeholder="节点 ID" clearable class="!w-44" @keyup.enter="searchTemp" />
                <ElSelect v-model="tempStatus" placeholder="全部状态" clearable class="!w-32" @change="searchTemp">
                  <ElOption label="有效" value="active" />
                  <ElOption label="已撤销" value="revoked" />
                  <ElOption label="已过期" value="expired" />
                </ElSelect>
                <ElButton type="primary" @click="searchTemp">查询</ElButton>
                <ElButton @click="resetTemp">重置</ElButton>
                <ElButton v-auth="'sdwan:policy:create'" type="primary" @click="openTempDialog" v-ripple>
                  新增临时授权
                </ElButton>
                <ElButton v-auth="'sdwan:policy:update'" :loading="reclaiming" @click="handleReclaim">
                  回收过期授权
                </ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>
          <ArtTable
            :loading="tempLoading"
            :columns="tempColumns"
            :data="tempData"
            :pagination="tempPagination"
            @pagination:size-change="tempHandleSizeChange"
            @pagination:current-change="tempHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <!-- 逃生授权 -->
      <ElTabPane label="逃生授权" name="escapeGrants">
        <ElCard class="art-table-card">
          <ArtTableHeader
            v-model:columns="escapeColumnChecks"
            :loading="escapeLoading"
            @refresh="escapeRefreshData"
          >
            <template #left>
              <ElSpace wrap>
                <ElInput v-model="escapeNodeId" placeholder="节点 ID" clearable class="!w-44" @keyup.enter="searchEscape" />
                <ElSelect v-model="escapeStatus" placeholder="全部状态" clearable class="!w-32" @change="searchEscape">
                  <ElOption label="有效" value="active" />
                  <ElOption label="已撤销" value="revoked" />
                  <ElOption label="已过期" value="expired" />
                </ElSelect>
                <ElButton type="primary" @click="searchEscape">查询</ElButton>
                <ElButton @click="resetEscape">重置</ElButton>
                <ElButton v-auth="'sdwan:policy:create'" type="primary" @click="openEscapeDialog" v-ripple>
                  新增逃生授权
                </ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>
          <ArtTable
            :loading="escapeLoading"
            :columns="escapeColumns"
            :data="escapeData"
            :pagination="escapePagination"
            @pagination:size-change="escapeHandleSizeChange"
            @pagination:current-change="escapeHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>
    </ElTabs>

    <!-- 安全域表单 -->
    <ElDialog
      v-model="domainDialogVisible"
      :title="domainEditingId ? '编辑安全域' : '新增安全域'"
      width="560px"
      align-center
      destroy-on-close
    >
      <ElForm ref="domainFormRef" :model="domainForm" :rules="domainRules" label-width="100px">
        <ElFormItem label="名称" prop="name">
          <ElInput v-model.trim="domainForm.name" placeholder="如：办公域" />
        </ElFormItem>
        <ElFormItem label="编码" prop="code">
          <ElInput v-model.trim="domainForm.code" placeholder="如：office" />
        </ElFormItem>
        <ElFormItem label="默认动作">
          <ElRadioGroup v-model="domainForm.defaultAction">
            <ElRadio value="allow">允许</ElRadio>
            <ElRadio value="deny">拒绝</ElRadio>
          </ElRadioGroup>
        </ElFormItem>
        <ElFormItem label="优先级">
          <ElInputNumber v-model="domainForm.priority" :min="0" :max="65535" controls-position="right" />
        </ElFormItem>
        <ElFormItem label="零信任">
          <ElSwitch v-model="domainForm.zeroTrust" />
        </ElFormItem>
        <ElFormItem label="描述">
          <ElInput v-model="domainForm.description" type="textarea" :rows="2" maxlength="255" />
        </ElFormItem>
        <ElFormItem label="备注">
          <ElInput v-model="domainForm.remark" type="textarea" :rows="2" maxlength="200" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="domainDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="domainSubmitting" @click="submitDomain">提交</ElButton>
      </template>
    </ElDialog>

    <!-- 策略表单 -->
    <ElDialog
      v-model="policyDialogVisible"
      :title="policyEditingId ? '编辑策略' : '新增策略'"
      width="760px"
      align-center
      destroy-on-close
    >
      <ElForm ref="policyFormRef" :model="policyForm" :rules="policyRules" label-width="100px">
        <ElRow :gutter="16">
          <ElCol :span="12">
            <ElFormItem label="策略名称" prop="name">
              <ElInput v-model.trim="policyForm.name" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="策略类型" prop="kind">
              <ElSelect v-model="policyForm.kind" class="w-full">
                <ElOption label="ACL" value="acl" />
                <ElOption label="安全域" value="domain" />
                <ElOption label="ABAC" value="abac" />
                <ElOption label="中继" value="relay" />
                <ElOption label="路由" value="route" />
                <ElOption label="NAT" value="nat" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="源安全域 ID">
              <ElInput v-model.trim="policyForm.srcDomain" placeholder="留空为 0" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="目标安全域 ID">
              <ElInput v-model.trim="policyForm.dstDomain" placeholder="留空为 0" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="源 CIDR" prop="srcCidr">
              <ElInput v-model.trim="policyForm.srcCidr" placeholder="如：10.0.0.0/8" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="目标 CIDR" prop="dstCidr">
              <ElInput v-model.trim="policyForm.dstCidr" placeholder="如：192.168.1.0/24" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="协议">
              <ElSelect v-model="policyForm.protocol" class="w-full">
                <ElOption label="任意" value="any" />
                <ElOption label="TCP" value="tcp" />
                <ElOption label="UDP" value="udp" />
                <ElOption label="ICMP" value="icmp" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="端口">
              <ElInput v-model.trim="policyForm.ports" placeholder="如：80,443 或留空" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="动作" prop="action">
              <ElSelect v-model="policyForm.action" class="w-full">
                <ElOption label="允许" value="allow" />
                <ElOption label="拒绝" value="deny" />
                <ElOption label="拒绝并回包" value="reject" />
                <ElOption label="中继" value="relay" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="优先级">
              <ElInputNumber v-model="policyForm.priority" :min="0" :max="65535" controls-position="right" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="网络 ID 列表">
              <ElInput v-model.trim="policyForm.networkIds" placeholder="逗号分隔，可留空" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="启用">
              <ElSwitch v-model="policyForm.enabled" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="生效时间">
              <ElDatePicker
                v-model="policyForm.validFrom"
                type="datetime"
                value-format="YYYY-MM-DDTHH:mm:ssZ"
                placeholder="可留空"
                class="!w-full"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="失效时间">
              <ElDatePicker
                v-model="policyForm.validTo"
                type="datetime"
                value-format="YYYY-MM-DDTHH:mm:ssZ"
                placeholder="可留空"
                class="!w-full"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="ABAC 条件">
              <ElInput v-model="policyForm.subject" type="textarea" :rows="2" placeholder="JSON 文本，可留空" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="备注">
              <ElInput v-model="policyForm.remark" type="textarea" :rows="2" maxlength="200" />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
      <template #footer>
        <ElButton @click="policyDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="policySubmitting" @click="submitPolicy">提交</ElButton>
      </template>
    </ElDialog>

    <!-- 临时授权表单 -->
    <ElDialog v-model="tempDialogVisible" title="新增临时授权" width="680px" align-center destroy-on-close>
      <ElForm ref="tempFormRef" :model="tempForm" :rules="tempRules" label-width="100px">
        <ElRow :gutter="16">
          <ElCol :span="12">
            <ElFormItem label="名称" prop="name">
              <ElInput v-model.trim="tempForm.name" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="策略 ID">
              <ElInput v-model.trim="tempForm.policyId" placeholder="可留空" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="节点 ID">
              <ElInput v-model.trim="tempForm.nodeId" placeholder="可留空" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="作用域">
              <ElInput v-model.trim="tempForm.scope" placeholder="如：node / global" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="源 CIDR" prop="srcCidr">
              <ElInput v-model.trim="tempForm.srcCidr" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="目标 CIDR" prop="dstCidr">
              <ElInput v-model.trim="tempForm.dstCidr" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="协议">
              <ElSelect v-model="tempForm.protocol" class="w-full">
                <ElOption label="任意" value="any" />
                <ElOption label="TCP" value="tcp" />
                <ElOption label="UDP" value="udp" />
                <ElOption label="ICMP" value="icmp" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="端口">
              <ElInput v-model.trim="tempForm.ports" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="生效时间">
              <ElDatePicker
                v-model="tempForm.validFrom"
                type="datetime"
                value-format="YYYY-MM-DDTHH:mm:ssZ"
                class="!w-full"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :span="12">
            <ElFormItem label="失效时间">
              <ElDatePicker
                v-model="tempForm.validTo"
                type="datetime"
                value-format="YYYY-MM-DDTHH:mm:ssZ"
                class="!w-full"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="申请原因" prop="reason">
              <ElInput v-model="tempForm.reason" type="textarea" :rows="2" maxlength="255" />
            </ElFormItem>
          </ElCol>
          <ElCol :span="24">
            <ElFormItem label="备注">
              <ElInput v-model="tempForm.remark" type="textarea" :rows="2" maxlength="200" />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
      <template #footer>
        <ElButton @click="tempDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="tempSubmitting" @click="submitTemp">提交</ElButton>
      </template>
    </ElDialog>

    <!-- 逃生授权表单 -->
    <ElDialog v-model="escapeDialogVisible" title="新增逃生授权" width="620px" align-center destroy-on-close>
      <ElForm ref="escapeFormRef" :model="escapeForm" :rules="escapeRules" label-width="100px">
        <ElFormItem label="节点 ID" prop="nodeId">
          <ElInput v-model.trim="escapeForm.nodeId" placeholder="授权节点 ID" />
        </ElFormItem>
        <ElFormItem label="作用域">
          <ElInput v-model.trim="escapeForm.scope" placeholder="如：node / global" />
        </ElFormItem>
        <ElFormItem label="生效时间">
          <ElDatePicker
            v-model="escapeForm.validFrom"
            type="datetime"
            value-format="YYYY-MM-DDTHH:mm:ssZ"
            class="!w-full"
          />
        </ElFormItem>
        <ElFormItem label="失效时间">
          <ElDatePicker
            v-model="escapeForm.validTo"
            type="datetime"
            value-format="YYYY-MM-DDTHH:mm:ssZ"
            class="!w-full"
          />
        </ElFormItem>
        <ElFormItem label="原因" prop="reason">
          <ElInput v-model="escapeForm.reason" type="textarea" :rows="2" maxlength="255" />
        </ElFormItem>
        <ElFormItem label="备注">
          <ElInput v-model="escapeForm.remark" type="textarea" :rows="2" maxlength="200" />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="escapeDialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="escapeSubmitting" @click="submitEscape">提交</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import ArtButtonMore from '@/components/core/forms/art-button-more/index.vue'
  import type { ButtonMoreItem } from '@/components/core/forms/art-button-more/index.vue'
  import { useTable } from '@/hooks/core/useTable'
  import {
    fetchSdwanSecurityDomains,
    createSdwanSecurityDomain,
    updateSdwanSecurityDomain,
    deleteSdwanSecurityDomain,
    fetchSdwanPolicies,
    createSdwanPolicy,
    updateSdwanPolicy,
    deleteSdwanPolicy,
    fetchSdwanTempGrants,
    createSdwanTempGrant,
    revokeSdwanTempGrant,
    fetchSdwanEscapeGrants,
    createSdwanEscapeGrant,
    revokeSdwanEscapeGrant,
    reclaimSdwanGrants,
    type SdwanSecurityDomain,
    type SdwanPolicy,
    type SdwanTempGrant,
    type SdwanEscapeGrant
  } from '@/api/sdwan'
  import { ElTag, ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanPolicy' })

  const activeTab = ref('domains')
  const reclaiming = ref(false)

  const grantStatusText: Record<string, string> = {
    active: '有效',
    revoked: '已撤销',
    expired: '已过期'
  }

  const grantStatusTag: Record<string, string> = {
    active: 'success',
    revoked: 'info',
    expired: 'warning'
  }

  // -------------------------------------------------------------------------
  // 安全域
  // -------------------------------------------------------------------------
  const domainKeyword = ref('')
  const domainDialogVisible = ref(false)
  const domainEditingId = ref<string | null>(null)
  const domainSubmitting = ref(false)
  const domainFormRef = ref<FormInstance>()
  const domainForm = reactive({
    name: '',
    code: '',
    defaultAction: 'deny',
    priority: 0,
    zeroTrust: false,
    description: '',
    remark: ''
  })
  const domainRules: FormRules = {
    name: [{ required: true, message: '请输入名称', trigger: 'blur' }],
    code: [{ required: true, message: '请输入编码', trigger: 'blur' }]
  }

  const {
    columns: domainColumns,
    columnChecks: domainColumnChecks,
    data: domainData,
    loading: domainLoading,
    pagination: domainPagination,
    getData: domainGetData,
    replaceSearchParams: domainReplaceSearch,
    resetSearchParams: domainResetSearch,
    handleSizeChange: domainHandleSizeChange,
    handleCurrentChange: domainHandleCurrentChange,
    refreshData: domainRefreshData,
    refreshCreate: domainRefreshCreate,
    refreshUpdate: domainRefreshUpdate,
    refreshRemove: domainRefreshRemove
  } = useTable({
    core: {
      apiFn: fetchSdwanSecurityDomains,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '名称', minWidth: 150 },
        { prop: 'code', label: '编码', minWidth: 140 },
        {
          prop: 'defaultAction',
          label: '默认动作',
          width: 100,
          formatter: (row: SdwanSecurityDomain) =>
            h(
              ElTag,
              { type: row.defaultAction === 'allow' ? 'success' : 'danger', size: 'small' },
              () => (row.defaultAction === 'allow' ? '允许' : '拒绝')
            )
        },
        { prop: 'priority', label: '优先级', width: 90 },
        {
          prop: 'zeroTrust',
          label: '零信任',
          width: 90,
          formatter: (row: SdwanSecurityDomain) => (row.zeroTrust ? '是' : '否')
        },
        { prop: 'description', label: '描述', minWidth: 180, showOverflowTooltip: true },
        {
          prop: 'createTime',
          label: '创建时间',
          width: 170,
          formatter: (row: SdwanSecurityDomain) => formatTime(row.createTime)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanSecurityDomain) =>
            h(ArtButtonMore, {
              list: [
                { key: 'edit', label: '编辑', icon: 'ri:edit-2-line', auth: 'sdwan:policy:update' },
                {
                  key: 'delete',
                  label: '删除',
                  icon: 'ri:delete-bin-4-line',
                  color: '#f56c6c',
                  auth: 'sdwan:policy:delete'
                }
              ],
              onClick: (item: ButtonMoreItem) =>
                item.key === 'edit' ? openDomainDialog(row) : confirmDeleteDomain(row)
            })
        }
      ]
    }
  })

  const searchDomains = () => {
    domainReplaceSearch({ keyword: domainKeyword.value || undefined })
    domainGetData()
  }
  const resetDomains = () => {
    domainKeyword.value = ''
    domainResetSearch()
    domainGetData()
  }
  const openDomainDialog = (row: SdwanSecurityDomain | null) => {
    domainEditingId.value = row?.id ?? null
    domainFormRef.value?.clearValidate()
    Object.assign(domainForm, {
      name: row?.name ?? '',
      code: row?.code ?? '',
      defaultAction: row?.defaultAction ?? 'deny',
      priority: row?.priority ?? 0,
      zeroTrust: row?.zeroTrust ?? false,
      description: row?.description ?? '',
      remark: row?.remark ?? ''
    })
    domainDialogVisible.value = true
  }
  const submitDomain = async () => {
    if (!domainFormRef.value) return
    const valid = await domainFormRef.value.validate().catch(() => false)
    if (!valid) return
    domainSubmitting.value = true
    try {
      if (domainEditingId.value) {
        await updateSdwanSecurityDomain(domainEditingId.value, { ...domainForm })
        domainRefreshUpdate()
      } else {
        await createSdwanSecurityDomain({ ...domainForm })
        domainRefreshCreate()
      }
      domainDialogVisible.value = false
    } finally {
      domainSubmitting.value = false
    }
  }
  const confirmDeleteDomain = async (row: SdwanSecurityDomain) => {
    try {
      await ElMessageBox.confirm(`确定删除安全域「${row.name}」吗？`, '删除确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanSecurityDomain(row.id)
    domainRefreshRemove()
  }

  // -------------------------------------------------------------------------
  // 访问策略
  // -------------------------------------------------------------------------
  const policyKeyword = ref('')
  const policyKind = ref<string | undefined>(undefined)
  const policyEnabled = ref<number | undefined>(undefined)
  const policyDialogVisible = ref(false)
  const policyEditingId = ref<string | null>(null)
  const policySubmitting = ref(false)
  const policyFormRef = ref<FormInstance>()
  const policyForm = reactive({
    name: '',
    kind: 'acl',
    srcDomain: '',
    dstDomain: '',
    srcCidr: '',
    dstCidr: '',
    protocol: 'any',
    ports: '',
    action: 'allow',
    priority: 0,
    subject: '',
    networkIds: '',
    enabled: true,
    validFrom: '',
    validTo: '',
    remark: ''
  })
  const policyRules: FormRules = {
    name: [{ required: true, message: '请输入策略名称', trigger: 'blur' }],
    srcCidr: [{ required: true, message: '请输入源 CIDR', trigger: 'blur' }],
    dstCidr: [{ required: true, message: '请输入目标 CIDR', trigger: 'blur' }]
  }

  const {
    columns: policyColumns,
    columnChecks: policyColumnChecks,
    data: policyData,
    loading: policyLoading,
    pagination: policyPagination,
    getData: policyGetData,
    replaceSearchParams: policyReplaceSearch,
    resetSearchParams: policyResetSearch,
    handleSizeChange: policyHandleSizeChange,
    handleCurrentChange: policyHandleCurrentChange,
    refreshData: policyRefreshData,
    refreshCreate: policyRefreshCreate,
    refreshUpdate: policyRefreshUpdate,
    refreshRemove: policyRefreshRemove
  } = useTable({
    core: {
      apiFn: fetchSdwanPolicies,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '策略名称', minWidth: 150 },
        { prop: 'kind', label: '类型', width: 90 },
        { prop: 'srcCidr', label: '源 CIDR', minWidth: 140 },
        { prop: 'dstCidr', label: '目标 CIDR', minWidth: 140 },
        { prop: 'protocol', label: '协议', width: 90 },
        { prop: 'ports', label: '端口', minWidth: 110 },
        {
          prop: 'action',
          label: '动作',
          width: 110,
          formatter: (row: SdwanPolicy) =>
            h(
              ElTag,
              { type: row.action === 'allow' ? 'success' : 'danger', size: 'small' },
              () => row.action || '-'
            )
        },
        { prop: 'priority', label: '优先级', width: 90 },
        { prop: 'version', label: '版本', width: 80 },
        {
          prop: 'enabled',
          label: '状态',
          width: 90,
          formatter: (row: SdwanPolicy) =>
            h(
              ElTag,
              { type: row.enabled ? 'success' : 'info', size: 'small' },
              () => (row.enabled ? '启用' : '停用')
            )
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanPolicy) =>
            h(ArtButtonMore, {
              list: [
                { key: 'edit', label: '编辑', icon: 'ri:edit-2-line', auth: 'sdwan:policy:update' },
                {
                  key: 'delete',
                  label: '删除',
                  icon: 'ri:delete-bin-4-line',
                  color: '#f56c6c',
                  auth: 'sdwan:policy:delete'
                }
              ],
              onClick: (item: ButtonMoreItem) =>
                item.key === 'edit' ? openPolicyDialog(row) : confirmDeletePolicy(row)
            })
        }
      ]
    }
  })

  const searchPolicies = () => {
    policyReplaceSearch({
      keyword: policyKeyword.value || undefined,
      kind: policyKind.value,
      enabled: policyEnabled.value
    })
    policyGetData()
  }
  const resetPolicies = () => {
    policyKeyword.value = ''
    policyKind.value = undefined
    policyEnabled.value = undefined
    policyResetSearch()
    policyGetData()
  }
  const openPolicyDialog = (row: SdwanPolicy | null) => {
    policyEditingId.value = row?.id ?? null
    policyFormRef.value?.clearValidate()
    Object.assign(policyForm, {
      name: row?.name ?? '',
      kind: row?.kind ?? 'acl',
      srcDomain: row?.srcDomain ?? '',
      dstDomain: row?.dstDomain ?? '',
      srcCidr: row?.srcCidr ?? '',
      dstCidr: row?.dstCidr ?? '',
      protocol: row?.protocol || 'any',
      ports: row?.ports ?? '',
      action: row?.action ?? 'allow',
      priority: row?.priority ?? 0,
      subject: row?.subject ?? '',
      networkIds: row?.networkIds ?? '',
      enabled: row?.enabled ?? true,
      validFrom: row?.validFrom ?? '',
      validTo: row?.validTo ?? '',
      remark: row?.remark ?? ''
    })
    policyDialogVisible.value = true
  }
  const submitPolicy = async () => {
    if (!policyFormRef.value) return
    const valid = await policyFormRef.value.validate().catch(() => false)
    if (!valid) return
    policySubmitting.value = true
    try {
      const payload = {
        ...policyForm,
        srcDomain: policyForm.srcDomain || '0',
        dstDomain: policyForm.dstDomain || '0',
        validFrom: policyForm.validFrom || undefined,
        validTo: policyForm.validTo || undefined
      }
      if (policyEditingId.value) {
        await updateSdwanPolicy(policyEditingId.value, payload)
        policyRefreshUpdate()
      } else {
        await createSdwanPolicy(payload)
        policyRefreshCreate()
      }
      policyDialogVisible.value = false
    } finally {
      policySubmitting.value = false
    }
  }
  const confirmDeletePolicy = async (row: SdwanPolicy) => {
    try {
      await ElMessageBox.confirm(`确定删除策略「${row.name}」吗？`, '删除确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await deleteSdwanPolicy(row.id)
    policyRefreshRemove()
  }

  // -------------------------------------------------------------------------
  // 临时授权
  // -------------------------------------------------------------------------
  const tempNodeId = ref('')
  const tempStatus = ref<string | undefined>(undefined)
  const tempDialogVisible = ref(false)
  const tempSubmitting = ref(false)
  const tempFormRef = ref<FormInstance>()
  const tempForm = reactive({
    name: '',
    policyId: '',
    nodeId: '',
    srcCidr: '',
    dstCidr: '',
    protocol: 'any',
    ports: '',
    reason: '',
    scope: '',
    validFrom: '',
    validTo: '',
    remark: ''
  })
  const tempRules: FormRules = {
    name: [{ required: true, message: '请输入名称', trigger: 'blur' }],
    srcCidr: [{ required: true, message: '请输入源 CIDR', trigger: 'blur' }],
    dstCidr: [{ required: true, message: '请输入目标 CIDR', trigger: 'blur' }],
    reason: [{ required: true, message: '请输入申请原因', trigger: 'blur' }]
  }

  const {
    columns: tempColumns,
    columnChecks: tempColumnChecks,
    data: tempData,
    loading: tempLoading,
    pagination: tempPagination,
    getData: tempGetData,
    replaceSearchParams: tempReplaceSearch,
    resetSearchParams: tempResetSearch,
    handleSizeChange: tempHandleSizeChange,
    handleCurrentChange: tempHandleCurrentChange,
    refreshData: tempRefreshData,
    refreshCreate: tempRefreshCreate
  } = useTable({
    core: {
      apiFn: fetchSdwanTempGrants,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'name', label: '名称', minWidth: 140 },
        { prop: 'nodeId', label: '节点 ID', minWidth: 150 },
        { prop: 'policyId', label: '策略 ID', minWidth: 150 },
        { prop: 'srcCidr', label: '源 CIDR', minWidth: 140 },
        { prop: 'dstCidr', label: '目标 CIDR', minWidth: 140 },
        { prop: 'protocol', label: '协议', width: 80 },
        { prop: 'ports', label: '端口', minWidth: 100 },
        {
          prop: 'status',
          label: '状态',
          width: 100,
          formatter: (row: SdwanTempGrant) =>
            h(
              ElTag,
              { type: (grantStatusTag[row.status || ''] || 'info') as any, size: 'small' },
              () => grantStatusText[row.status || ''] || row.status || '-'
            )
        },
        {
          prop: 'validTo',
          label: '失效时间',
          width: 170,
          formatter: (row: SdwanTempGrant) => formatTime(row.validTo)
        },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanTempGrant) =>
            h(ArtButtonMore, {
              list: [
                {
                  key: 'revoke',
                  label: '撤销授权',
                  icon: 'ri:close-circle-line',
                  color: '#f56c6c',
                  auth: 'sdwan:policy:update',
                  disabled: row.status !== 'active'
                }
              ],
              onClick: () => confirmRevokeTemp(row)
            })
        }
      ]
    }
  })

  const searchTemp = () => {
    tempReplaceSearch({ nodeId: tempNodeId.value || undefined, status: tempStatus.value })
    tempGetData()
  }
  const resetTemp = () => {
    tempNodeId.value = ''
    tempStatus.value = undefined
    tempResetSearch()
    tempGetData()
  }
  const openTempDialog = () => {
    tempFormRef.value?.clearValidate()
    Object.assign(tempForm, {
      name: '',
      policyId: '',
      nodeId: '',
      srcCidr: '',
      dstCidr: '',
      protocol: 'any',
      ports: '',
      reason: '',
      scope: '',
      validFrom: '',
      validTo: '',
      remark: ''
    })
    tempDialogVisible.value = true
  }
  const submitTemp = async () => {
    if (!tempFormRef.value) return
    const valid = await tempFormRef.value.validate().catch(() => false)
    if (!valid) return
    tempSubmitting.value = true
    try {
      await createSdwanTempGrant({
        ...tempForm,
        policyId: tempForm.policyId || '0',
        nodeId: tempForm.nodeId || '0',
        validFrom: tempForm.validFrom || undefined,
        validTo: tempForm.validTo || undefined
      })
      tempDialogVisible.value = false
      tempRefreshCreate()
    } finally {
      tempSubmitting.value = false
    }
  }
  const confirmRevokeTemp = async (row: SdwanTempGrant) => {
    try {
      await ElMessageBox.confirm(`确定撤销临时授权「${row.name}」吗？`, '撤销确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await revokeSdwanTempGrant(row.id)
    tempRefreshData()
  }

  // -------------------------------------------------------------------------
  // 逃生授权
  // -------------------------------------------------------------------------
  const escapeNodeId = ref('')
  const escapeStatus = ref<string | undefined>(undefined)
  const escapeDialogVisible = ref(false)
  const escapeSubmitting = ref(false)
  const escapeFormRef = ref<FormInstance>()
  const escapeForm = reactive({
    nodeId: '',
    reason: '',
    scope: '',
    validFrom: '',
    validTo: '',
    remark: ''
  })
  const escapeRules: FormRules = {
    nodeId: [{ required: true, message: '请输入节点 ID', trigger: 'blur' }],
    reason: [{ required: true, message: '请输入原因', trigger: 'blur' }]
  }

  const {
    columns: escapeColumns,
    columnChecks: escapeColumnChecks,
    data: escapeData,
    loading: escapeLoading,
    pagination: escapePagination,
    getData: escapeGetData,
    replaceSearchParams: escapeReplaceSearch,
    resetSearchParams: escapeResetSearch,
    handleSizeChange: escapeHandleSizeChange,
    handleCurrentChange: escapeHandleCurrentChange,
    refreshData: escapeRefreshData,
    refreshCreate: escapeRefreshCreate
  } = useTable({
    core: {
      apiFn: fetchSdwanEscapeGrants,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'nodeId', label: '节点 ID', minWidth: 160 },
        { prop: 'scope', label: '作用域', minWidth: 120 },
        { prop: 'reason', label: '原因', minWidth: 200, showOverflowTooltip: true },
        {
          prop: 'status',
          label: '状态',
          width: 100,
          formatter: (row: SdwanEscapeGrant) =>
            h(
              ElTag,
              { type: (grantStatusTag[row.status || ''] || 'info') as any, size: 'small' },
              () => grantStatusText[row.status || ''] || row.status || '-'
            )
        },
        {
          prop: 'validFrom',
          label: '生效时间',
          width: 170,
          formatter: (row: SdwanEscapeGrant) => formatTime(row.validFrom)
        },
        {
          prop: 'validTo',
          label: '失效时间',
          width: 170,
          formatter: (row: SdwanEscapeGrant) => formatTime(row.validTo)
        },
        { prop: 'approvedBy', label: '审批人', minWidth: 120 },
        {
          prop: 'operation',
          label: '操作',
          width: 90,
          fixed: 'right',
          formatter: (row: SdwanEscapeGrant) =>
            h(ArtButtonMore, {
              list: [
                {
                  key: 'revoke',
                  label: '撤销授权',
                  icon: 'ri:close-circle-line',
                  color: '#f56c6c',
                  auth: 'sdwan:policy:update',
                  disabled: row.status !== 'active'
                }
              ],
              onClick: () => confirmRevokeEscape(row)
            })
        }
      ]
    }
  })

  const searchEscape = () => {
    escapeReplaceSearch({ nodeId: escapeNodeId.value || undefined, status: escapeStatus.value })
    escapeGetData()
  }
  const resetEscape = () => {
    escapeNodeId.value = ''
    escapeStatus.value = undefined
    escapeResetSearch()
    escapeGetData()
  }
  const openEscapeDialog = () => {
    escapeFormRef.value?.clearValidate()
    Object.assign(escapeForm, {
      nodeId: '',
      reason: '',
      scope: '',
      validFrom: '',
      validTo: '',
      remark: ''
    })
    escapeDialogVisible.value = true
  }
  const submitEscape = async () => {
    if (!escapeFormRef.value) return
    const valid = await escapeFormRef.value.validate().catch(() => false)
    if (!valid) return
    escapeSubmitting.value = true
    try {
      await createSdwanEscapeGrant({
        ...escapeForm,
        validFrom: escapeForm.validFrom || undefined,
        validTo: escapeForm.validTo || undefined
      })
      escapeDialogVisible.value = false
      escapeRefreshCreate()
    } finally {
      escapeSubmitting.value = false
    }
  }
  const confirmRevokeEscape = async (row: SdwanEscapeGrant) => {
    try {
      await ElMessageBox.confirm(`确定撤销节点 ${row.nodeId} 的逃生授权吗？`, '撤销确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    await revokeSdwanEscapeGrant(row.id)
    escapeRefreshData()
  }

  // -------------------------------------------------------------------------
  // 回收
  // -------------------------------------------------------------------------
  const handleReclaim = async () => {
    try {
      await ElMessageBox.confirm('确定回收所有已过期的临时授权与逃生授权吗？', '回收确认', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
      })
    } catch {
      return
    }
    reclaiming.value = true
    try {
      const result = await reclaimSdwanGrants()
      ElMessage.success(`已回收 ${result?.reclaimed ?? 0} 条过期授权`)
      tempRefreshData()
      escapeRefreshData()
    } finally {
      reclaiming.value = false
    }
  }
</script>
