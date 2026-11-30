<script setup lang="ts">
import { computed, h, onMounted, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  NButton,
  NSpace,
  NSwitch,
  NTag,
  NTooltip,
  useDialog,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import { rulesApi } from '@/api'
import { asnLabel, formatBytes, formatTime } from '@/utils/format'
import type { IpGeo, NodeItem, RuleItem, RuleStatus, TargetHealth } from '@/types/api'
import RuleDrawer from './RuleDrawer.vue'
import RuleTrafficModal from './RuleTrafficModal.vue'
import SvgIcon from './SvgIcon.vue'

const props = withDefaults(
  defineProps<{
    rules: RuleItem[]
    nodes: NodeItem[]
    loading?: boolean
    hideNodeColumn?: boolean
    fixedNodeId?: number
  }>(),
  {
    loading: false,
    hideNodeColumn: false,
  },
)

const emit = defineEmits<{
  refresh: []
}>()

const router = useRouter()
const message = useMessage()
const dialog = useDialog()

const drawerOpen = ref(false)
const editingRule = ref<RuleItem | null>(null)
const trafficModalOpen = ref(false)
const trafficRule = ref<RuleItem | null>(null)
const togglingIds = ref<Set<number>>(new Set())
const viewportWidth = ref(typeof window !== 'undefined' ? window.innerWidth : 1440)
const isMobile = computed(() => viewportWidth.value < 768)

function handleResize() {
  viewportWidth.value = window.innerWidth
}

onMounted(() => {
  window.addEventListener('resize', handleResize)
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
})

const nodeNameMap = computed(() => {
  const map = new Map<number, string>()
  for (const n of props.nodes) map.set(n.id, n.name)
  return map
})

function openCreate() {
  editingRule.value = null
  drawerOpen.value = true
}

function openEdit(rule: RuleItem) {
  editingRule.value = rule
  drawerOpen.value = true
}

function openTraffic(rule: RuleItem) {
  trafficRule.value = rule
  trafficModalOpen.value = true
}

defineExpose({ openCreate })

async function handleToggle(rule: RuleItem) {
  togglingIds.value.add(rule.id)
  try {
    await rulesApi.toggle(rule.id)
    emit('refresh')
  } catch (err) {
    message.error(err instanceof Error ? err.message : '操作失败')
  } finally {
    togglingIds.value.delete(rule.id)
  }
}

function confirmResetTraffic(rule: RuleItem) {
  dialog.warning({
    title: '清零流量',
    content: `确认将规则「${rule.name}」的累计上下行流量清零吗？`,
    positiveText: '确认清零',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await rulesApi.resetTraffic(rule.id)
        message.success('已清零流量')
        emit('refresh')
      } catch (err) {
        message.error(err instanceof Error ? err.message : '清零失败')
      }
    },
  })
}

function confirmDelete(rule: RuleItem) {
  dialog.error({
    title: '删除规则',
    content: `确认删除规则「${rule.name}」吗？删除后将立即停止转发且无法恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await rulesApi.remove(rule.id)
        message.success('已删除规则')
        emit('refresh')
      } catch (err) {
        message.error(err instanceof Error ? err.message : '删除失败')
      }
    },
  })
}

const statusMeta: Record<RuleStatus, { type: 'success' | 'warning' | 'error' | 'default'; label: string }> = {
  running: { type: 'success', label: '运行中' },
  pending: { type: 'warning', label: '同步中' },
  error: { type: 'error', label: '异常' },
  stopped: { type: 'default', label: '已停止' },
}

function geoText(geo?: IpGeo) {
  return [geo?.region, asnLabel(geo)].filter(Boolean).join(' · ')
}

const columns = computed<DataTableColumns<RuleItem>>(() => {
  const vw = viewportWidth.value
  const compact = vw < 1400
  const nameMinWidth = compact ? 184 : 232
  const nodeWidth = compact ? 118 : 152
  const listenWidth = compact ? 106 : 114
  const remoteWidth = vw >= 1600 ? 220 : compact ? 120 : 140
  const protoWidth = compact ? 64 : 76
  const statusWidth = compact ? 60 : 64
  const trafficWidth = compact ? 84 : 98
  const enabledWidth = compact ? 48 : 50
  const actionWidth = compact ? 136 : 142
  const cols: DataTableColumns<RuleItem> = [
    {
      title: '名称',
      key: 'name',
      minWidth: nameMinWidth,
      render(row) {
        return h('div', { style: 'display:flex;align-items:center;gap:5px;min-width:0' }, [
          h(
            NTooltip,
            {},
            {
              trigger: () => h('span', { class: 'nowrap-ellipsis', style: 'font-weight: 500' }, row.name),
              default: () => row.name,
            },
          ),
          row.conn_log
            ? h(
                NTooltip,
                {},
                {
                  trigger: () =>
                    h(
                      'span',
                      {
                        class: 'conn-log-icon',
                        onClick: () => router.push({ path: '/logs', query: { tab: 'connections', rule_id: String(row.id) } }),
                      },
                      [h(SvgIcon, { name: 'logs', size: 12 })],
                    ),
                  default: () => '已开启连接日志（点击查看）',
                },
              )
            : null,
        ])
      },
    },
  ]

  if (!props.hideNodeColumn) {
    cols.push({
      title: '节点',
      key: 'node_id',
      width: nodeWidth,
      render(row) {
        const name = nodeNameMap.value.get(row.node_id) || `#${row.node_id}`
        return h(
          NTooltip,
          {},
          {
            trigger: () =>
              h(
                NButton,
                {
                  text: true,
                  type: 'primary',
                  size: 'small',
                  style: 'max-width: 100%',
                  onClick: () => router.push(`/nodes/${row.node_id}`),
                },
                { default: () => h('span', { class: 'nowrap-ellipsis' }, name) },
              ),
            default: () => name,
          },
        )
      },
    })
  }

  cols.push(
    {
      title: '监听',
      key: 'listen',
      width: listenWidth,
      render(row) {
        const addr = `${row.listen_addr || '0.0.0.0'}:${row.listen_port}`
        return h(
          NTooltip,
          {},
          {
            trigger: () => h('span', { class: 'mono nowrap-ellipsis', style: 'font-size: 12.5px' }, addr),
            default: () => h('span', { class: 'mono' }, addr),
          },
        )
      },
    },
    {
      title: '目标',
      key: 'remote',
      width: remoteWidth,
      render(row) {
        const extras = row.extra_remotes || []
        const healthMap = new Map<string, TargetHealth>()
        for (const hItem of row.targets_health || []) {
          healthMap.set(hItem.target, hItem)
        }
        const isUdp = row.protocol === 'udp'
        const mainH = healthMap.get(row.remote)

        const formatTip = (target: string, th?: TargetHealth) => {
          const lines = [`目标: ${target}`]
          const geo = geoText(row.target_geo?.[target])
          if (geo) lines.push(geo)
          if (th) {
            lines.push(th.ok ? `状态: 正常 (${th.latency_ms} ms)` : `状态: 异常${th.err ? ` (${th.err})` : ''}`)
            if (th.checked_at) lines.push(`检查时间: ${formatTime(th.checked_at)}`)
            if (isUdp) lines.push('仅供参考（TCP 探测）')
          } else if (row.health_check === false) {
            lines.push('健康检查: 已关闭')
          }
          return lines.join('\n')
        }

        const mainTrigger = h('span', { class: 'target-pill' }, [
          mainH
            ? h('span', { class: ['health-dot', mainH.ok ? 'ok' : 'err'] })
            : null,
          h('span', { class: ['mono nowrap-ellipsis', mainH && !mainH.ok ? 'target-err' : ''] }, row.remote),
          mainH
            ? h(
                'span',
                { class: ['mono health-ms', mainH.ok ? '' : 'err'] },
                mainH.ok ? `${mainH.latency_ms}ms` : '异常',
              )
            : null,
        ])

        const mainEl = h(
          NTooltip,
          {},
          {
            trigger: () => mainTrigger,
            default: () => h('div', { class: 'mono', style: 'font-size: 12px; white-space: pre-line' }, formatTip(row.remote, mainH)),
          },
        )

        if (extras.length === 0) return mainEl

        const anyExtraBad = extras.some((e) => {
          const eh = healthMap.get(e)
          return eh && !eh.ok
        })
        const tipLines = [
          `主目标: ${row.remote}${mainH ? (mainH.ok ? ` (${mainH.latency_ms}ms)` : ` (异常: ${mainH.err || '失败'})`) : ''}`,
          geoText(row.target_geo?.[row.remote]),
          ...extras.map((e, i) => {
            const eh = healthMap.get(e)
            const st = eh ? (eh.ok ? ` (${eh.latency_ms}ms)` : ` (异常: ${eh.err || '失败'})`) : ''
            const geo = geoText(row.target_geo?.[e])
            return `额外 #${i + 1}: ${e}${st}${geo ? `\n${geo}` : ''}`
          }),
          ...(row.balance ? [`均衡: ${row.balance}`] : []),
          ...(row.failover ? ['故障转移: 已开启'] : []),
          ...(isUdp ? ['注: UDP 规则健康结果仅供参考（TCP 探测）'] : []),
        ]
        return h('div', { style: 'display: flex; align-items: center; gap: 6px; min-width: 0' }, [
          mainEl,
          h(
            NTooltip,
            {},
            {
              trigger: () =>
                h(
                  NTag,
                  { size: 'tiny', type: anyExtraBad ? 'error' : 'info', bordered: false, style: 'flex-shrink: 0' },
                  () => `+${extras.length}`,
                ),
              default: () =>
                h('div', { class: 'mono', style: 'font-size: 12px; white-space: pre-line' }, tipLines.filter(Boolean).join('\n')),
            },
          ),
        ])
      },
    },
    {
      title: '协议',
      key: 'protocol',
      width: protoWidth,
      render(row) {
        return h(NTag, { size: 'small', bordered: false, style: 'white-space: nowrap' }, () => row.protocol.toUpperCase())
      },
    },
    {
      title: '状态',
      key: 'status',
      width: statusWidth,
      render(row) {
        const meta = statusMeta[row.status] || { type: 'default', label: row.status }
        const tag = h(NTag, { size: 'small', type: meta.type, bordered: false, style: 'white-space: nowrap' }, () => meta.label)
        if (row.status === 'error' && row.status_msg) {
          return h(
            NTooltip,
            {},
            {
              trigger: () => tag,
              default: () => h('div', { style: 'max-width: 320px; word-break: break-word' }, row.status_msg),
            },
          )
        }
        return tag
      },
    },
    {
      title: '上行',
      key: 'traffic_up',
      width: trafficWidth,
      render: (row) => h('span', { class: 'mono', style: 'white-space: nowrap; font-size: 12px' }, formatBytes(row.traffic_up)),
    },
    {
      title: '下行',
      key: 'traffic_down',
      width: trafficWidth,
      render: (row) => h('span', { class: 'mono', style: 'white-space: nowrap; font-size: 12px' }, formatBytes(row.traffic_down)),
    },
    {
      title: '启用',
      key: 'enabled',
      width: enabledWidth,
      render(row) {
        return h(NSwitch, {
          size: 'small',
          value: row.enabled,
          loading: togglingIds.value.has(row.id),
          onUpdateValue: () => handleToggle(row),
        })
      },
    },
    {
      title: '操作',
      key: 'actions',
      width: actionWidth,
      fixed: 'right',
      render(row) {
        return h(NSpace, { size: 2, wrap: false }, () => [
          h(NButton, { size: 'tiny', quaternary: true, type: 'primary', style: 'padding: 0 4px', onClick: () => openTraffic(row) }, () => '流量'),
          h(NButton, { size: 'tiny', quaternary: true, style: 'padding: 0 4px', onClick: () => openEdit(row) }, () => '编辑'),
          h(NButton, { size: 'tiny', quaternary: true, type: 'warning', style: 'padding: 0 4px', onClick: () => confirmResetTraffic(row) }, () => '清零'),
          h(NButton, { size: 'tiny', quaternary: true, type: 'error', style: 'padding: 0 4px', onClick: () => confirmDelete(row) }, () => '删除'),
        ])
      },
    },
  )

  return cols
})

const scrollWidth = computed(() =>
  columns.value.reduce((total, col) => {
    const w = 'width' in col && col.width ? Number(col.width) : 'minWidth' in col && col.minWidth ? Number(col.minWidth) : 0
    return total + (Number.isFinite(w) ? w : 0)
  }, 0),
)
</script>

<template>
  <n-data-table
    v-if="!isMobile"
    class="rule-table"
    :columns="columns"
    :data="rules"
    :loading="loading"
    :row-key="(row: RuleItem) => row.id"
    :scroll-x="scrollWidth"
    table-layout="fixed"
    size="small"
  />

  <n-spin v-else :show="loading">
    <div v-if="rules.length > 0" class="rule-mobile-list">
      <div v-for="row in rules" :key="row.id" class="rm-card">
        <div class="rm-head">
          <div class="rm-title-wrap">
            <span class="rm-name">{{ row.name }}</span>
            <span
              v-if="row.conn_log"
              class="conn-log-icon"
              title="已开启连接日志"
              @click="router.push({ path: '/logs', query: { tab: 'connections', rule_id: String(row.id) } })"
            >
              <SvgIcon name="logs" :size="12" />
            </span>
          </div>
          <div class="rm-right">
            <n-tag size="tiny" :type="(statusMeta[row.status] || { type: 'default' }).type" :bordered="false">
              {{ (statusMeta[row.status] || { label: row.status }).label }}
            </n-tag>
            <n-switch
              size="small"
              :value="row.enabled"
              :loading="togglingIds.has(row.id)"
              @update:value="handleToggle(row)"
            />
          </div>
        </div>

        <div class="rm-route mono">
          <span>{{ row.listen_addr || '0.0.0.0' }}:{{ row.listen_port }}</span>
          <span class="rm-arrow">→</span>
          <span>{{ row.remote }}</span>
          <n-tooltip v-if="row.extra_remotes?.length" trigger="click">
            <template #trigger><n-tag size="tiny" type="info" :bordered="false">+{{ row.extra_remotes.length }}</n-tag></template>
            <div style="max-width: 235px; overflow-wrap: anywhere">
              <div v-for="target in row.extra_remotes" :key="target">
                {{ target }}<span v-if="geoText(row.target_geo?.[target])"> · {{ geoText(row.target_geo?.[target]) }}</span>
              </div>
            </div>
          </n-tooltip>
        </div>
        <div v-if="geoText(row.target_geo?.[row.remote])" class="rm-target-geo">{{ geoText(row.target_geo?.[row.remote]) }}</div>

        <div v-if="row.status === 'error' && row.status_msg" class="rm-err">{{ row.status_msg }}</div>

        <div class="rm-meta">
          <span v-if="!hideNodeColumn">{{ nodeNameMap.get(row.node_id) || `#${row.node_id}` }}</span>
          <n-tag size="tiny" :bordered="false">{{ row.protocol.toUpperCase() }}</n-tag>
          <span class="mono">↑ {{ formatBytes(row.traffic_up) }}</span>
          <span class="mono">↓ {{ formatBytes(row.traffic_down) }}</span>
        </div>

        <div class="rm-actions">
          <n-button size="tiny" secondary type="primary" @click="openTraffic(row)">流量 / 延迟</n-button>
          <n-button size="tiny" secondary @click="openEdit(row)">编辑</n-button>
          <n-button size="tiny" secondary type="warning" @click="confirmResetTraffic(row)">清零</n-button>
          <n-button size="tiny" secondary type="error" @click="confirmDelete(row)">删除</n-button>
        </div>
      </div>
    </div>
    <n-empty v-else description="暂无转发规则" size="small" style="padding: 28px 0" />
  </n-spin>

  <RuleDrawer
    v-model:show="drawerOpen"
    :rule="editingRule"
    :nodes="nodes"
    :fixed-node-id="fixedNodeId"
    @saved="emit('refresh')"
  />

  <RuleTrafficModal v-model:show="trafficModalOpen" :rule="trafficRule" />
</template>

<style>
.rule-table .n-data-table-th,
.rule-table .n-data-table-td {
  padding: 8px 8px !important;
  font-size: 13px;
}

.rm-target-geo { margin-top: 4px; color: var(--fg-text-2); font-size: 12px; overflow-wrap: anywhere; }
.conn-log-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border-radius: 6px;
  background: var(--fg-primary-soft);
  color: var(--fg-primary);
  cursor: pointer;
  flex-shrink: 0;
}

.target-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  max-width: 100%;
}

.health-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
}

.health-dot.ok {
  background: var(--fg-ok);
}

.health-dot.err {
  background: var(--fg-err);
}

.target-err {
  color: var(--fg-err);
}

.health-ms {
  font-size: 11px;
  color: var(--fg-text-3);
  flex-shrink: 0;
}

.health-ms.err {
  color: var(--fg-err);
  font-weight: 600;
}

.rule-mobile-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.rm-card {
  padding: 12px;
  border-radius: 10px;
  border: 1px solid var(--fg-border);
  background: var(--fg-surface-2);
}

.rm-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.rm-title-wrap {
  display: flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}

.rm-name {
  font-weight: 600;
  font-size: 14px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.rm-right {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.rm-route {
  margin-top: 8px;
  font-size: 12px;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  word-break: break-all;
}

.rm-arrow {
  color: var(--fg-primary);
  font-weight: 700;
}

.rm-err {
  margin-top: 6px;
  font-size: 11.5px;
  color: var(--fg-err);
  word-break: break-word;
}

.rm-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 8px;
  font-size: 12px;
  color: var(--fg-text-2);
}

.rm-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 10px;
  padding-top: 8px;
  border-top: 1px solid var(--fg-border-subtle);
}
</style>
