<!-- SDWAN 证书管理（只读台账） -->
<template>
  <div class="sdwan-cert-page art-full-height">
    <ElCard class="art-table-card">
      <ArtTableHeader v-model:columns="columnChecks" :loading="loading" @refresh="refreshData">
        <template #left>
          <ElSpace wrap>
            <ElInput
              v-model="keyword"
              placeholder="搜索序列号 / 主题 / 指纹"
              clearable
              class="!w-60"
              @keyup.enter="handleSearch"
              @clear="handleSearch"
            />
            <ElInput v-model="nodeId" placeholder="节点 ID" clearable class="!w-44" @keyup.enter="handleSearch" />
            <ElInput v-model="networkId" placeholder="网络 ID" clearable class="!w-44" @keyup.enter="handleSearch" />
            <ElSelect v-model="status" placeholder="全部状态" clearable class="!w-32" @change="handleSearch">
              <ElOption label="有效" value="issued" />
              <ElOption label="已续期" value="renewed" />
              <ElOption label="已吊销" value="revoked" />
            </ElSelect>
            <ElSelect v-model="kind" placeholder="全部类型" clearable class="!w-32" @change="handleSearch">
              <ElOption label="数据面证书（Nebula）" value="nebula" />
              <ElOption label="管理面证书" value="mgmt" />
            </ElSelect>
            <ElButton type="primary" @click="handleSearch">查询</ElButton>
            <ElButton @click="handleReset">重置</ElButton>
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
  </div>
</template>

<script setup lang="ts">
  import { useTable } from '@/hooks/core/useTable'
  import { fetchSdwanCerts, type SdwanCert } from '@/api/sdwan'
  import { ElTag } from 'element-plus'
  import { formatTime } from '@/utils/web-basic'

  defineOptions({ name: 'SdwanCert' })

  const keyword = ref('')
  const nodeId = ref('')
  const networkId = ref('')
  const status = ref<string | undefined>(undefined)
  const kind = ref<string | undefined>(undefined)

  const statusText: Record<string, string> = {
    active: '有效',
    expired: '已过期',
    revoked: '已吊销'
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
      apiFn: fetchSdwanCerts,
      apiParams: { current: 1, size: 10 },
      columnsFactory: () => [
        { type: 'index', width: 60, label: '序号' },
        { prop: 'serial', label: '序列号', minWidth: 180, showOverflowTooltip: true },
        { prop: 'subject', label: '主题', minWidth: 200, showOverflowTooltip: true },
        { prop: 'kind', label: '类型', width: 110 },
        { prop: 'nodeId', label: '节点 ID', minWidth: 160 },
        { prop: 'networkId', label: '网络 ID', minWidth: 160 },
        { prop: 'caId', label: 'CA ID', minWidth: 140 },
        { prop: 'fingerprint', label: '指纹', minWidth: 220, showOverflowTooltip: true },
        {
          prop: 'status',
          label: '状态',
          width: 100,
          formatter: (row: SdwanCert) =>
            h(
              ElTag,
              { type: row.status === 'active' ? 'success' : 'info', size: 'small' },
              () => statusText[row.status || ''] || row.status || '-'
            )
        },
        {
          prop: 'notBefore',
          label: '生效时间',
          width: 170,
          formatter: (row: SdwanCert) => formatTime(row.notBefore)
        },
        {
          prop: 'notAfter',
          label: '到期时间',
          width: 170,
          formatter: (row: SdwanCert) => formatTime(row.notAfter)
        },
        {
          prop: 'revokedAt',
          label: '吊销时间',
          width: 170,
          formatter: (row: SdwanCert) => formatTime(row.revokedAt)
        },
        { prop: 'revokeReason', label: '吊销原因', minWidth: 160, showOverflowTooltip: true }
      ]
    }
  })

  const handleSearch = () => {
    replaceSearchParams({
      keyword: keyword.value || undefined,
      nodeId: nodeId.value || undefined,
      networkId: networkId.value || undefined,
      status: status.value,
      kind: kind.value
    })
    getData()
  }

  const handleReset = () => {
    keyword.value = ''
    nodeId.value = ''
    networkId.value = ''
    status.value = undefined
    kind.value = undefined
    resetSearchParams()
    getData()
  }
</script>
