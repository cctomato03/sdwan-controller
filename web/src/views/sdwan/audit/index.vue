<!-- SDWAN 审计 -->
<template>
  <div class="sdwan-audit-page art-full-height">
    <ElTabs v-model="activeTab" class="sdwan-tabs">
      <ElTabPane label="链路追踪" name="traces">
        <ElCard class="art-table-card">
          <ArtTableHeader v-model:columns="traceColumnChecks" :loading="traceLoading" @refresh="traceRefreshData">
            <template #left>
              <ElSpace wrap>
                <ElInput v-model="traceForm.traceId" placeholder="追踪 ID" clearable class="!w-44" @keyup.enter="searchTraces" />
                <ElInput v-model="traceForm.msgId" placeholder="消息 ID" clearable class="!w-44" @keyup.enter="searchTraces" />
                <ElInput
                  v-model="traceForm.parentMsgId"
                  placeholder="父消息 ID"
                  clearable
                  class="!w-44"
                  @keyup.enter="searchTraces"
                />
                <ElInput v-model="traceForm.stage" placeholder="阶段" clearable class="!w-36" @keyup.enter="searchTraces" />
                <ElInput
                  v-model="traceForm.decision"
                  placeholder="决策"
                  clearable
                  class="!w-36"
                  @keyup.enter="searchTraces"
                />
                <ElInput v-model="traceForm.nodeId" placeholder="节点 ID" clearable class="!w-44" @keyup.enter="searchTraces" />
                <ElInput
                  v-model="traceForm.networkId"
                  placeholder="网络 ID"
                  clearable
                  class="!w-44"
                  @keyup.enter="searchTraces"
                />
                <ElButton type="primary" @click="searchTraces">查询</ElButton>
                <ElButton @click="resetTraces">重置</ElButton>
                <ElButton v-auth="'sdwan:audit:verify'" type="warning" :loading="verifying" @click="handleVerify">
                  校验审计链
                </ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>

          <ArtTable
            :loading="traceLoading"
            :columns="traceColumns"
            :data="traceData"
            :pagination="tracePagination"
            @pagination:size-change="traceHandleSizeChange"
            @pagination:current-change="traceHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>

      <ElTabPane label="数据记录" name="dataRecords">
        <ElCard class="art-table-card">
          <ArtTableHeader v-model:columns="recordColumnChecks" :loading="recordLoading" @refresh="recordRefreshData">
            <template #left>
              <ElSpace wrap>
                <ElInput v-model="recordForm.nodeId" placeholder="节点 ID" clearable class="!w-44" @keyup.enter="searchRecords" />
                <ElInput
                  v-model="recordForm.networkId"
                  placeholder="网络 ID"
                  clearable
                  class="!w-44"
                  @keyup.enter="searchRecords"
                />
                <ElInput v-model="recordForm.kind" placeholder="记录类型" clearable class="!w-36" @keyup.enter="searchRecords" />
                <ElButton type="primary" @click="searchRecords">查询</ElButton>
                <ElButton @click="resetRecords">重置</ElButton>
              </ElSpace>
            </template>
          </ArtTableHeader>

          <ArtTable
            :loading="recordLoading"
            :columns="recordColumns"
            :data="recordData"
            :pagination="recordPagination"
            @pagination:size-change="recordHandleSizeChange"
            @pagination:current-change="recordHandleCurrentChange"
          />
        </ElCard>
      </ElTabPane>
    </ElTabs>

    <!-- 校验结果 -->
    <ElDialog v-model="verifyVisible" title="审计链校验结果" width="680px" align-center destroy-on-close>
      <ElAlert
        :type="verifyResult?.valid || verifyResult?.ok ? 'success' : 'error'"
        :title="verifyResult?.valid || verifyResult?.ok ? '审计链完整' : '审计链校验失败'"
        :closable="false"
        show-icon
      >
        <div v-if="verifyResult?.message">{{ verifyResult.message }}</div>
      </ElAlert>
      <ElDescriptions v-if="verifyResult" class="mt-4" :column="2" border>
        <ElDescriptionsItem label="租户 ID">{{ verifyResult.tenantId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="记录总数">{{ verifyResult.total ?? '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="链头序号">{{ verifyResult.headSeq ?? '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="链头哈希">
          <span class="break-all">{{ verifyResult.headHash || '-' }}</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="断链序号">{{ verifyResult.brokenSeq ?? '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="断链记录 ID">{{ verifyResult.brokenRecordId || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="原因">{{ verifyResult.reason || '-' }}</ElDescriptionsItem>
        <ElDescriptionsItem label="期望前哈希">
          <span class="break-all">{{ verifyResult.expectedPrevHash || '-' }}</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="实际前哈希">
          <span class="break-all">{{ verifyResult.actualPrevHash || '-' }}</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="期望哈希">
          <span class="break-all">{{ verifyResult.expectedHash || '-' }}</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="实际哈希">
          <span class="break-all">{{ verifyResult.actualHash || '-' }}</span>
        </ElDescriptionsItem>
      </ElDescriptions>
      <template #footer>
        <ElButton @click="verifyVisible = false">关闭</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { useTable } from '@/hooks/core/useTable'
  import {
    fetchSdwanTraces,
    verifySdwanTraceChain,
    fetchSdwanDataRecords,
    type SdwanTrace,
    type SdwanDataRecord,
    type SdwanTraceVerifyResult
  } from '@/api/sdwan'
  import { formatTime } from '@/utils/web-basic'
  import { isHttpError } from '@/utils/http/error'

  defineOptions({ name: 'SdwanAudit' })

  const activeTab = ref('traces')

  // -------------------------------------------------------------------------
  // 链路追踪
  // -------------------------------------------------------------------------
  const traceForm = reactive({
    traceId: '',
    msgId: '',
    parentMsgId: '',
    stage: '',
    decision: '',
    nodeId: '',
    networkId: ''
  })

  const {
    columns: traceColumns,
    columnChecks: traceColumnChecks,
    data: traceData,
    loading: traceLoading,
    pagination: tracePagination,
    getData: traceGetData,
    replaceSearchParams: traceReplaceSearch,
    resetSearchParams: traceResetSearch,
    handleSizeChange: traceHandleSizeChange,
    handleCurrentChange: traceHandleCurrentChange,
    refreshData: traceRefreshData
  } = useTable({
    core: {
      apiFn: fetchSdwanTraces,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'seq', label: '序号值', width: 90 },
        { prop: 'traceId', label: '追踪 ID', minWidth: 150 },
        { prop: 'msgId', label: '消息 ID', minWidth: 150 },
        { prop: 'parentMsgId', label: '父消息 ID', minWidth: 150 },
        { prop: 'stage', label: '阶段', width: 110 },
        { prop: 'decision', label: '决策', width: 110 },
        { prop: 'nodeId', label: '节点 ID', minWidth: 150 },
        { prop: 'networkId', label: '网络 ID', minWidth: 150 },
        { prop: 'subject', label: '主体', minWidth: 140, showOverflowTooltip: true },
        { prop: 'hash', label: '哈希', minWidth: 190, showOverflowTooltip: true },
        {
          prop: 'occurredAt',
          label: '发生时间',
          width: 170,
          formatter: (row: SdwanTrace) => formatTime(row.occurredAt)
        }
      ]
    }
  })

  const searchTraces = () => {
    traceReplaceSearch({
      traceId: traceForm.traceId || undefined,
      msgId: traceForm.msgId || undefined,
      parentMsgId: traceForm.parentMsgId || undefined,
      stage: traceForm.stage || undefined,
      decision: traceForm.decision || undefined,
      nodeId: traceForm.nodeId || undefined,
      networkId: traceForm.networkId || undefined
    })
    traceGetData()
  }

  const resetTraces = () => {
    Object.assign(traceForm, {
      traceId: '',
      msgId: '',
      parentMsgId: '',
      stage: '',
      decision: '',
      nodeId: '',
      networkId: ''
    })
    traceResetSearch()
    traceGetData()
  }

  // 校验
  const verifying = ref(false)
  const verifyVisible = ref(false)
  const verifyResult = ref<SdwanTraceVerifyResult | null>(null)

  const handleVerify = async () => {
    verifying.value = true
    try {
      verifyResult.value = await verifySdwanTraceChain()
      verifyVisible.value = true
    } catch (err) {
      // 断链时后端返回 HTTP 400（code=70604），校验明细在响应体的 data 字段中。
      // axios 对非 2xx 会 reject，必须从 HttpError.data 里取出明细并展示，
      // 否则用户只能看到通用报错、看不到具体断点。
      const body = isHttpError(err) ? (err.data as { data?: SdwanTraceVerifyResult } | undefined) : undefined
      const detail = body?.data
      if (detail && typeof detail === 'object' && typeof detail.total === 'number') {
        verifyResult.value = detail
        verifyVisible.value = true
        return
      }
      throw err
    } finally {
      verifying.value = false
    }
  }

  // -------------------------------------------------------------------------
  // 数据记录
  // -------------------------------------------------------------------------
  const recordForm = reactive({ nodeId: '', networkId: '', kind: '' })

  const {
    columns: recordColumns,
    columnChecks: recordColumnChecks,
    data: recordData,
    loading: recordLoading,
    pagination: recordPagination,
    getData: recordGetData,
    replaceSearchParams: recordReplaceSearch,
    resetSearchParams: recordResetSearch,
    handleSizeChange: recordHandleSizeChange,
    handleCurrentChange: recordHandleCurrentChange,
    refreshData: recordRefreshData
  } = useTable({
    core: {
      apiFn: fetchSdwanDataRecords,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'nodeId', label: '节点 ID', minWidth: 160 },
        { prop: 'networkId', label: '网络 ID', minWidth: 160 },
        { prop: 'kind', label: '记录类型', width: 120 },
        { prop: 'payload', label: '载荷', minWidth: 240, showOverflowTooltip: true },
        { prop: 'hash', label: '哈希', minWidth: 200, showOverflowTooltip: true },
        {
          prop: 'occurredAt',
          label: '发生时间',
          width: 170,
          formatter: (row: SdwanDataRecord) => formatTime(row.occurredAt)
        },
        {
          prop: 'createTime',
          label: '创建时间',
          width: 170,
          formatter: (row: SdwanDataRecord) => formatTime(row.createTime)
        }
      ]
    }
  })

  const searchRecords = () => {
    recordReplaceSearch({
      nodeId: recordForm.nodeId || undefined,
      networkId: recordForm.networkId || undefined,
      kind: recordForm.kind || undefined
    })
    recordGetData()
  }

  const resetRecords = () => {
    Object.assign(recordForm, { nodeId: '', networkId: '', kind: '' })
    recordResetSearch()
    recordGetData()
  }
</script>

<style scoped>
  .break-all {
    word-break: break-all;
  }
</style>