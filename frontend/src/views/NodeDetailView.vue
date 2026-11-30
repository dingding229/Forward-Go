<script setup lang="ts">
import NodeIpCell from '@/components/NodeIpCell.vue'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useDialog, useMessage } from 'naive-ui'
import { nodesApi, rulesApi, statsApi, systemApi } from '@/api'
import { copyText, formatBytes, formatRelativeTime, formatTime, formatUpgradeFailReason, formatUptime } from '@/utils/format'
import type { NodeItem, RuleItem, SystemInfo, TrafficPoint, TrafficRange } from '@/types/api'
import TrafficChart from '@/components/TrafficChart.vue'
import RuleTable from '@/components/RuleTable.vue'
import NodeFormModal from '@/components/NodeFormModal.vue'
import NodeInstallModal from '@/components/NodeInstallModal.vue'
import NodeUpgradeModal from '@/components/NodeUpgradeModal.vue'
import SvgIcon from '@/components/SvgIcon.vue'

const route = useRoute()
const router = useRouter()
const message = useMessage()
const dialog = useDialog()

const nodeId = computed(() => Number(route.params.id))

const node = ref<NodeItem | null>(null)
const sysInfo = ref<SystemInfo | null>(null)
const rules = ref<RuleItem[]>([])
const range = ref<TrafficRange>('24h')
const trafficPoints = ref<TrafficPoint[]>([])
const loading = ref(false)
const chartLoading = ref(false)
const showToken = ref(false)

const formModalOpen = ref(false)
const installModalOpen = ref(false)
const upgradeModalOpen = ref(false)
const ruleTableRef = ref<InstanceType<typeof RuleTable> | null>(null)
const viewportWidth = ref(typeof window !== 'undefined' ? window.innerWidth : 1280)
const descColumns = computed(() => (viewportWidth.value < 640 ? 1 : viewportWidth.value < 1024 ? 2 : 3))

function handleResize() {
  viewportWidth.value = window.innerWidth
}

let timer: number | null = null

const isUpgrading = computed(() =>
  ['pending', 'downloading', 'installing'].includes(node.value?.upgrade?.state || ''),
)

const unhealthyTargetCount = computed(() =>
  rules.value.reduce((s, r) => s + (r.targets_health?.filter((h) => !h.ok).length || 0), 0),
)

const shouldSuggestMerged = computed(
  () => (node.value?.rule_count || rules.value.length) > 100 && (node.value?.core_mode || 'per_rule') === 'per_rule',
)

function schedulePoll() {
  if (timer !== null) clearTimeout(timer)
  const delay = isUpgrading.value ? 3_000 : 10_000
  timer = window.setTimeout(async () => {
    await loadAll(true)
    schedulePoll()
  }, delay)
}

async function loadAll(silent = false) {
  if (!nodeId.value) return
  if (!silent) loading.value = true
  try {
    const [n, r] = await Promise.all([nodesApi.get(nodeId.value), rulesApi.list(nodeId.value)])
    node.value = n
    rules.value = r
  } catch (err) {
    if (!silent) {
      message.error(err instanceof Error ? err.message : '加载节点详情失败')
    }
  } finally {
    loading.value = false
  }
}

async function loadTraffic() {
  if (!nodeId.value) return
  chartLoading.value = true
  try {
    trafficPoints.value = await statsApi.traffic({ range: range.value, node_id: nodeId.value })
  } catch (err) {
    message.error(err instanceof Error ? err.message : '加载节点流量失败')
  } finally {
    chartLoading.value = false
  }
}

watch(range, () => {
  loadTraffic()
})

watch(nodeId, () => {
  loadAll()
  loadTraffic()
})

onMounted(async () => {
  window.addEventListener('resize', handleResize)
  systemApi.info().then((info) => (sysInfo.value = info)).catch(() => {})
  await loadAll()
  loadTraffic()
  schedulePoll()
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
  if (timer !== null) clearTimeout(timer)
})

async function handleUpgraded() {
  await loadAll(true)
  schedulePoll()
}

async function handleCopyToken() {
  if (!node.value?.token) return
  const ok = await copyText(node.value.token)
  if (ok) message.success('Token 已复制')
  else message.error('复制失败')
}

function confirmResetToken() {
  if (!node.value) return
  dialog.warning({
    title: '重置节点 Token',
    content: `确认重置节点「${node.value.name}」的 Token 吗？旧连接将立即断开。`,
    positiveText: '确认重置',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (!node.value) return
      try {
        node.value = await nodesApi.resetToken(node.value.id)
        message.success('Token 已重置')
        installModalOpen.value = true
      } catch (err) {
        message.error(err instanceof Error ? err.message : '重置失败')
      }
    },
  })
}

const memText = computed(() => {
  const sys = node.value?.sys
  if (!sys || !sys.mem_total) return '-'
  const pct = Math.round((sys.mem_used / sys.mem_total) * 100)
  return `${formatBytes(sys.mem_used)} / ${formatBytes(sys.mem_total)} (${pct}%)`
})
</script>

<template>
  <div class="page-header">
    <div style="display: flex; align-items: center; gap: 10px; flex-wrap: wrap">
      <n-button size="small" quaternary @click="router.push('/nodes')">
        <template #icon><SvgIcon name="back" :size="15" /></template>
        返回
      </n-button>
      <h2 class="page-title">{{ node?.name || `节点 #${nodeId}` }}</h2>
      <n-tag v-if="node" :type="node.online ? 'success' : 'default'" size="small" :bordered="false" round>
        <span :class="['status-dot', node.online ? 'online' : 'offline']" style="margin-right: 4px" />
        {{ node.online ? '在线' : '离线' }}
      </n-tag>
      <n-tag v-if="isUpgrading" type="info" size="small" :bordered="false" round>
        更新中 ({{ node?.upgrade?.state }})
      </n-tag>
      <n-tag v-else-if="node?.online && node?.upgrade_available" type="warning" size="small" :bordered="false" round>
        可更新被控
      </n-tag>
    </div>

    <n-space :size="8" wrap>
      <n-button
        v-if="node?.online && node?.upgrade_available"
        size="small"
        type="primary"
        :loading="isUpgrading"
        @click="upgradeModalOpen = true"
      >
        <template #icon><SvgIcon name="upgrade" :size="14" /></template>
        一键更新被控
      </n-button>
      <n-button
        size="small"
        secondary
        @click="router.push({ path: '/logs', query: { tab: 'node', node_id: String(nodeId) } })"
      >
        <template #icon><SvgIcon name="logs" :size="14" /></template>
        查看日志
      </n-button>
      <n-button size="small" secondary @click="installModalOpen = true">
        <template #icon><SvgIcon name="terminal" :size="14" /></template>
        安装命令
      </n-button>
      <n-button size="small" secondary @click="formModalOpen = true">编辑</n-button>
      <n-button size="small" secondary type="warning" @click="confirmResetToken">重置 Token</n-button>
    </n-space>
  </div>

  <n-alert
    v-if="node?.upgrade?.state === 'failed' && node?.upgrade_available"
    type="error"
    :bordered="false"
    style="margin-bottom: 14px"
  >
    上次被控更新失败：{{ formatUpgradeFailReason(node.upgrade.msg) }}
  </n-alert>

  <n-alert
    v-if="shouldSuggestMerged"
    type="warning"
    :bordered="false"
    style="margin-bottom: 14px"
  >
    <div style="display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap">
      <span>当前节点规则数超过 100 且处于「独立进程」模式，建议切换为「合并为单进程」模式以降低内存占用。</span>
      <n-button size="tiny" type="warning" secondary @click="formModalOpen = true">切换模式</n-button>
    </div>
  </n-alert>

  <n-spin :show="loading && !node">
    <n-card v-if="node" size="small" class="fg-card" title="节点信息" style="margin-bottom: 16px">
      <n-descriptions label-placement="left" :column="descColumns" bordered size="small" class="node-desc">
        <n-descriptions-item label="IP 地址">
          <NodeIpCell :node="node" />
        </n-descriptions-item>
        <n-descriptions-item label="fwd-agent / fwd-core">
          <span class="mono">{{ node.agent_version || '-' }} / {{ node.core_version || '-' }}</span>
        </n-descriptions-item>
        <n-descriptions-item label="最后在线">
          <span :title="formatTime(node.last_seen)">{{ formatRelativeTime(node.last_seen) }}</span>
        </n-descriptions-item>
        <n-descriptions-item label="CPU / 负载">
          <span class="mono">
            {{ node.sys ? `${node.sys.cpu.toFixed(1)}% / ${node.sys.load1.toFixed(2)}` : '-' }}
          </span>
        </n-descriptions-item>
        <n-descriptions-item label="内存占用">
          <span class="mono">{{ memText }}</span>
        </n-descriptions-item>
        <n-descriptions-item label="运行时长">
          {{ formatUptime(node.sys?.uptime) }}
        </n-descriptions-item>
        <n-descriptions-item label="运行模式">
          <n-tag size="tiny" :type="node.core_mode === 'merged' ? 'info' : 'default'" :bordered="false">
            {{ node.core_mode === 'merged' ? '合并为单进程' : '每条规则独立进程' }}
          </n-tag>
        </n-descriptions-item>
        <n-descriptions-item label="转发进程 / 内存">
          <span class="mono">
            {{ node.sys?.core_procs != null ? `${node.sys.core_procs} 进程` : '-' }}
            <template v-if="node.sys?.core_rss"> / {{ formatBytes(node.sys.core_rss) }}</template>
          </span>
        </n-descriptions-item>
        <n-descriptions-item label="异常目标数">
          <n-tag v-if="unhealthyTargetCount > 0" size="tiny" type="error" :bordered="false" round>
            {{ unhealthyTargetCount }} 个异常
          </n-tag>
          <n-tag v-else size="tiny" type="success" :bordered="false" round>0 异常</n-tag>
        </n-descriptions-item>
        <n-descriptions-item label="累计流量">
          <span class="mono">↑ {{ formatBytes(node.traffic_up) }} / ↓ {{ formatBytes(node.traffic_down) }}</span>
        </n-descriptions-item>
        <n-descriptions-item label="节点 Token" :span="descColumns > 1 ? 2 : 1">
          <n-space align="center" :size="6">
            <span class="mono" style="font-size: 12px; word-break: break-all">
              {{ showToken ? (node.token || '-') : '••••••••••••••••••••••••' }}
            </span>
            <n-button size="tiny" quaternary @click="showToken = !showToken">
              {{ showToken ? '隐藏' : '显示' }}
            </n-button>
            <n-button v-if="node.token" size="tiny" quaternary type="primary" @click="handleCopyToken">
              复制
            </n-button>
          </n-space>
        </n-descriptions-item>
        <n-descriptions-item v-if="node.remark" label="备注" :span="descColumns">
          {{ node.remark }}
        </n-descriptions-item>
      </n-descriptions>
    </n-card>
  </n-spin>

  <n-card size="small" class="fg-card" style="margin-bottom: 16px">
    <template #header>节点流量曲线</template>
    <template #header-extra>
      <div class="fg-seg">
        <button :class="{ active: range === '24h' }" @click="range = '24h'">24 小时</button>
        <button :class="{ active: range === '7d' }" @click="range = '7d'">7 天</button>
        <button :class="{ active: range === '30d' }" @click="range = '30d'">30 天</button>
      </div>
    </template>
    <TrafficChart :data="trafficPoints" :range="range" :loading="chartLoading" height="270px" />
  </n-card>

  <n-card size="small" class="fg-card">
    <template #header>转发规则（{{ rules.length }}）</template>
    <template #header-extra>
      <n-button size="small" type="primary" @click="ruleTableRef?.openCreate()">
        <template #icon><SvgIcon name="plus" :size="14" /></template>
        新增规则
      </n-button>
    </template>
    <RuleTable
      ref="ruleTableRef"
      :rules="rules"
      :nodes="node ? [node] : []"
      :loading="loading"
      :hide-node-column="true"
      :fixed-node-id="nodeId"
      @refresh="loadAll(true)"
    />
  </n-card>

  <NodeFormModal v-model:show="formModalOpen" :node="node" @saved="loadAll(true)" />
  <NodeInstallModal
    v-model:show="installModalOpen"
    :node-id="node?.id ?? null"
    :node-name="node?.name"
  />
  <NodeUpgradeModal
    v-model:show="upgradeModalOpen"
    mode="single"
    :node="node"
    :target-version="sysInfo?.agent_version"
    @upgraded="handleUpgraded"
  />
</template>

<style scoped>
.node-desc :deep(.n-descriptions-table-header) {
  white-space: nowrap;
}
</style>
