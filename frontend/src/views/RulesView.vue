<script setup lang="ts">
import GeoAttribution from '@/components/GeoAttribution.vue'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { nodesApi, rulesApi } from '@/api'
import type { NodeItem, RuleItem } from '@/types/api'
import RuleTable from '@/components/RuleTable.vue'
import SvgIcon from '@/components/SvgIcon.vue'

const message = useMessage()

const nodes = ref<NodeItem[]>([])
const rules = ref<RuleItem[]>([])
const selectedNodeId = ref<number | null>(null)
const keyword = ref('')
const loading = ref(false)
const ruleTableRef = ref<InstanceType<typeof RuleTable> | null>(null)

let timer: number | null = null

const nodeFilterOptions = computed(() => [
  { label: '全部节点', value: 0 },
  ...nodes.value.map((n) => ({
    label: `${n.name}${n.online ? '' : ' (离线)'}`,
    value: n.id,
  })),
])

const filterValue = computed({
  get: () => selectedNodeId.value ?? 0,
  set: (v: number) => {
    selectedNodeId.value = v === 0 ? null : v
  },
})

const filteredRules = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return rules.value
  return rules.value.filter(
    (r) =>
      r.name.toLowerCase().includes(q) ||
      String(r.listen_port).includes(q) ||
      r.remote.toLowerCase().includes(q),
  )
})

async function loadData(silent = false) {
  if (!silent) loading.value = true
  try {
    const [nodeList, ruleList] = await Promise.all([
      nodesApi.list(),
      rulesApi.list(selectedNodeId.value ?? undefined),
    ])
    nodes.value = nodeList
    rules.value = ruleList
  } catch (err) {
    if (!silent) {
      message.error(err instanceof Error ? err.message : '加载转发规则失败')
    }
  } finally {
    loading.value = false
  }
}

watch(selectedNodeId, () => {
  loadData()
})

onMounted(() => {
  loadData()
  timer = window.setInterval(() => loadData(true), 10_000)
})

onUnmounted(() => {
  if (timer !== null) clearInterval(timer)
})
</script>

<template>
  <div class="page-header">
    <h2 class="page-title">转发规则</h2>
    <n-space :size="8" wrap>
      <n-select
        v-model:value="filterValue"
        :options="nodeFilterOptions"
        size="small"
        style="width: 170px"
      />
      <n-input
        v-model:value="keyword"
        size="small"
        clearable
        placeholder="搜索名称 / 端口 / 目标"
        style="width: 190px"
      />
      <n-button size="small" secondary :loading="loading" @click="loadData()">
        <template #icon><SvgIcon name="refresh" :size="14" /></template>
        刷新
      </n-button>
      <n-button size="small" type="primary" :disabled="nodes.length === 0" @click="ruleTableRef?.openCreate()">
        <template #icon><SvgIcon name="plus" :size="14" /></template>
        新增规则
      </n-button>
    </n-space>
  </div>

  <n-card size="small" class="fg-card">
    <RuleTable
      ref="ruleTableRef"
      :rules="filteredRules"
      :nodes="nodes"
      :loading="loading"
      @refresh="loadData(true)"
    />
  </n-card>
  <GeoAttribution />
</template>
