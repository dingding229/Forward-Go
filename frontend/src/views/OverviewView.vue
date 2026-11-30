<script setup lang="ts">
import { computed, h, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useMessage, type DataTableColumns } from 'naive-ui'
import { nodesApi, statsApi } from '@/api'
import { formatBytes, formatRelativeTime } from '@/utils/format'
import type { NodeItem, StatsOverview, TopRuleItem, TrafficPoint, TrafficRange } from '@/types/api'
import TrafficChart from '@/components/TrafficChart.vue'
import SvgIcon from '@/components/SvgIcon.vue'

const router = useRouter()
const message = useMessage()

const overview = ref<StatsOverview>({
  node_total: 0,
  node_online: 0,
  rule_total: 0,
  rule_running: 0,
  traffic_up: 0,
  traffic_down: 0,
  today_up: 0,
  today_down: 0,
})

const nodes = ref<NodeItem[]>([])
const range = ref<TrafficRange>('24h')
const trafficPoints = ref<TrafficPoint[]>([])
const topRules = ref<TopRuleItem[]>([])
const loading = ref(false)
const chartLoading = ref(false)

let timer: number | null = null

const upgradeableCount = computed(() => nodes.value.filter((n) => n.upgrade_available).length)
const unhealthyTargetCount = computed(() => {
  if (typeof overview.value.unhealthy_targets === 'number') return overview.value.unhealthy_targets
  return nodes.value.reduce((s, n) => s + (n.unhealthy_targets || 0), 0)
})

async function fetchAll(silent = false) {
  if (!silent) {
    loading.value = true
    chartLoading.value = true
  }
  try {
    const [ov, pts, top, nodeList] = await Promise.all([
      statsApi.overview(),
      statsApi.traffic({ range: range.value }),
      statsApi.top(range.value, 10),
      nodesApi.list(),
    ])
    overview.value = ov
    trafficPoints.value = pts
    topRules.value = top
    nodes.value = nodeList
  } catch (err) {
    if (!silent) {
      message.error(err instanceof Error ? err.message : '加载概览数据失败')
    }
  } finally {
    loading.value = false
    chartLoading.value = false
  }
}

async function fetchChartAndTop() {
  chartLoading.value = true
  try {
    const [pts, top] = await Promise.all([
      statsApi.traffic({ range: range.value }),
      statsApi.top(range.value, 10),
    ])
    trafficPoints.value = pts
    topRules.value = top
  } catch (err) {
    message.error(err instanceof Error ? err.message : '加载流量数据失败')
  } finally {
    chartLoading.value = false
  }
}

watch(range, () => {
  fetchChartAndTop()
})

onMounted(() => {
  fetchAll()
  timer = window.setInterval(() => fetchAll(true), 30_000)
})

onUnmounted(() => {
  if (timer !== null) clearInterval(timer)
})

const topColumns: DataTableColumns<TopRuleItem> = [
  {
    title: '#',
    key: 'rank',
    width: 38,
    render: (_row, index) => h('span', { class: 'mono' }, index + 1),
  },
  {
    title: '规则名称',
    key: 'rule_name',
    minWidth: 120,
    ellipsis: { tooltip: true },
  },
  {
    title: '所属节点',
    key: 'node_name',
    minWidth: 90,
    ellipsis: { tooltip: true },
  },
  {
    title: '上行',
    key: 'up',
    width: 84,
    render: (row) => h('span', { class: 'mono', style: 'white-space: nowrap; font-size: 12px' }, formatBytes(row.up)),
  },
  {
    title: '下行',
    key: 'down',
    width: 84,
    render: (row) => h('span', { class: 'mono', style: 'white-space: nowrap; font-size: 12px' }, formatBytes(row.down)),
  },
  {
    title: '合计',
    key: 'total',
    width: 86,
    render: (row) => h('span', { class: 'mono', style: 'font-weight: 600; white-space: nowrap; font-size: 12px' }, formatBytes(row.up + row.down)),
  },
]
</script>

<template>
  <div class="page-header">
    <div>
      <h2 class="page-title">概览</h2>
      <div class="page-sub">全网节点与转发流量实时汇总（每 30 秒自动刷新）</div>
    </div>
    <n-button size="small" secondary :loading="loading" @click="fetchAll()">
      <template #icon><SvgIcon name="refresh" :size="14" /></template>
      刷新
    </n-button>
  </div>

  <n-grid cols="1 s:2 l:4" responsive="screen" :x-gap="14" :y-gap="14" style="margin-bottom: 16px">
    <n-gi>
      <n-card size="small" class="fg-card">
        <div class="kpi-row">
          <div>
            <div class="kpi-label">在线节点 / 总数</div>
            <div class="kpi-val mono">
              <span>{{ overview.node_online }}</span>
              <span class="kpi-sep">/ {{ overview.node_total }}</span>
            </div>
            <div class="kpi-sub">
              <n-tag v-if="upgradeableCount > 0" size="tiny" type="warning" :bordered="false" round>
                {{ upgradeableCount }} 台可升级
              </n-tag>
              <n-tag v-else size="tiny" type="success" :bordered="false" round>版本一致</n-tag>
            </div>
          </div>
          <div class="kpi-icon"><SvgIcon name="nodes" :size="18" /></div>
        </div>
      </n-card>
    </n-gi>

    <n-gi>
      <n-card size="small" class="fg-card">
        <div class="kpi-row">
          <div>
            <div class="kpi-label">运行规则 / 总数</div>
            <div class="kpi-val mono">
              <span>{{ overview.rule_running }}</span>
              <span class="kpi-sep">/ {{ overview.rule_total }}</span>
            </div>
            <div class="kpi-sub">
              <n-tag v-if="unhealthyTargetCount > 0" size="tiny" type="error" :bordered="false" round>
                异常目标 {{ unhealthyTargetCount }}
              </n-tag>
              <n-tag v-else size="tiny" type="success" :bordered="false" round>目标全部健康</n-tag>
            </div>
          </div>
          <div class="kpi-icon"><SvgIcon name="rules" :size="18" /></div>
        </div>
      </n-card>
    </n-gi>

    <n-gi>
      <n-card size="small" class="fg-card">
        <div class="kpi-row">
          <div>
            <div class="kpi-label">今日流量</div>
            <div class="kpi-val mono" style="font-size: 20px">
              {{ formatBytes(overview.today_up + overview.today_down) }}
            </div>
            <div class="kpi-sub mono">
              ↑ {{ formatBytes(overview.today_up) }} · ↓ {{ formatBytes(overview.today_down) }}
            </div>
          </div>
          <div class="kpi-icon"><SvgIcon name="chart" :size="18" /></div>
        </div>
      </n-card>
    </n-gi>

    <n-gi>
      <n-card size="small" class="fg-card">
        <div class="kpi-row">
          <div>
            <div class="kpi-label">累计总流量</div>
            <div class="kpi-val mono" style="font-size: 20px">
              {{ formatBytes(overview.traffic_up + overview.traffic_down) }}
            </div>
            <div class="kpi-sub mono">
              ↑ {{ formatBytes(overview.traffic_up) }} · ↓ {{ formatBytes(overview.traffic_down) }}
            </div>
          </div>
          <div class="kpi-icon"><SvgIcon name="clock" :size="18" /></div>
        </div>
      </n-card>
    </n-gi>
  </n-grid>

  <n-card size="small" class="fg-card" style="margin-bottom: 16px">
    <template #header>全网流量趋势</template>
    <template #header-extra>
      <div class="fg-seg">
        <button :class="{ active: range === '24h' }" @click="range = '24h'">24 小时</button>
        <button :class="{ active: range === '7d' }" @click="range = '7d'">7 天</button>
        <button :class="{ active: range === '30d' }" @click="range = '30d'">30 天</button>
      </div>
    </template>
    <TrafficChart :data="trafficPoints" :range="range" :loading="chartLoading" height="280px" />
  </n-card>

  <n-grid cols="1 l:12" responsive="screen" :x-gap="16" :y-gap="16">
    <n-gi span="1 l:7">
      <n-card size="small" class="fg-card" title="流量 Top 10 规则">
        <n-data-table
          :columns="topColumns"
          :data="topRules"
          :loading="chartLoading"
          :row-key="(row: TopRuleItem) => row.rule_id"
          :scroll-x="502"
          size="small"
        />
      </n-card>
    </n-gi>

    <n-gi span="1 l:5">
      <n-card size="small" class="fg-card" title="节点状态一览">
        <template #header-extra>
          <n-tag size="small" type="success" :bordered="false" round>
            {{ overview.node_online }} / {{ overview.node_total }} 在线
          </n-tag>
        </template>
        <div v-if="nodes.length > 0" class="node-list">
          <div
            v-for="n in nodes"
            :key="n.id"
            class="node-row"
            @click="router.push(`/nodes/${n.id}`)"
          >
            <div class="node-left">
              <span :class="['status-dot', n.online ? 'online' : 'offline']" />
              <span class="node-name">{{ n.name }}</span>
              <n-tag v-if="n.upgrade?.state === 'downloading' || n.upgrade?.state === 'installing'" size="tiny" type="info" :bordered="false" round>
                更新中
              </n-tag>
              <n-tag v-else-if="n.upgrade_available" size="tiny" type="warning" :bordered="false" round>
                可更新
              </n-tag>
            </div>
            <div class="node-right mono">
              <template v-if="n.online">
                CPU {{ n.sys ? `${n.sys.cpu.toFixed(1)}%` : '-' }} · {{ n.rule_count }} 规则
              </template>
              <template v-else>
                离线 {{ formatRelativeTime(n.last_seen) }}
              </template>
            </div>
          </div>
        </div>
        <n-empty v-else description="暂无节点" size="small" />
      </n-card>
    </n-gi>
  </n-grid>
</template>

<style scoped>
.kpi-row {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 8px;
}

.kpi-row > div:first-child {
  min-width: 0;
}

.kpi-label {
  font-size: 12.5px;
  color: var(--fg-text-2);
  font-weight: 500;
}

.kpi-val {
  font-size: 24px;
  font-weight: 700;
  line-height: 1.25;
  margin-top: 6px;
}

.kpi-sep {
  font-size: 15px;
  color: var(--fg-text-3);
  font-weight: 500;
  margin-left: 3px;
}

.kpi-sub {
  font-size: 11.5px;
  color: var(--fg-text-2);
  margin-top: 6px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.kpi-icon {
  width: 36px;
  height: 36px;
  border-radius: 10px;
  background: var(--fg-primary-soft);
  color: var(--fg-primary);
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.node-list {
  display: flex;
  flex-direction: column;
}

.node-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 6px;
  border-bottom: 1px solid var(--fg-border-subtle);
  cursor: pointer;
  border-radius: 6px;
  transition: background 0.15s;
}

.node-row:last-child {
  border-bottom: 0;
}

.node-row:hover {
  background: var(--fg-surface-hover);
}

.node-left {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.node-name {
  font-weight: 600;
  font-size: 13px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.node-right {
  font-size: 12px;
  color: var(--fg-text-2);
  white-space: nowrap;
  flex-shrink: 0;
}
</style>
