<script setup lang="ts">
import IpDetails from '@/components/IpDetails.vue'
import { computed, h, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { NTag, useDialog, useMessage, type DataTableColumns } from 'naive-ui'
import { logsApi, nodesApi, rulesApi } from '@/api'
import { ApiError } from '@/api/client'
import { copyText, formatTime } from '@/utils/format'
import type {
  AuditLogItem,
  ConnLogItem,
  NodeItem,
  NodeLogLine,
  RuleItem,
  SystemLogItem,
  TopIpItem,
} from '@/types/api'
import SvgIcon from '@/components/SvgIcon.vue'

type LogTab = 'audit' | 'system' | 'node' | 'connections'

const route = useRoute()
const router = useRouter()
const message = useMessage()
const dialog = useDialog()

const activeTab = ref<LogTab>('audit')
const nodes = ref<NodeItem[]>([])
const rules = ref<RuleItem[]>([])

// 1. Audit logs
const auditFilter = reactive({
  action: '',
  ip: '',
  range: '24h' as '24h' | '7d' | '30d' | '90d',
  page: 1,
  size: 50,
})
const auditLoading = ref(false)
const auditItems = ref<AuditLogItem[]>([])
const auditTotal = ref(0)

// 2. System logs
const sysFilter = reactive({
  level: '' as '' | 'info' | 'warn' | 'error',
  q: '',
  autoRefresh: true,
})
const sysLoading = ref(false)
const sysLogs = ref<SystemLogItem[]>([])
let sysTimer: number | null = null

// 3. Node logs
const nodeLogFilter = reactive({
  nodeId: null as number | null,
  ruleId: 0,
  lines: 200,
})
const nodeLogLoading = ref(false)
const nodeLogLines = ref<NodeLogLine[]>([])
const nodeOfflineError = ref('')
let nodeRequest = 0
let ready = false

// 4. Connection logs
const connFilter = reactive({
  nodeId: 0,
  ruleId: 0,
  ip: '',
  range: '24h' as '24h' | '7d',
  size: 100,
})
const connLoading = ref(false)
const topIpsLoading = ref(false)
const connItems = ref<ConnLogItem[]>([])
const connCursorStack = ref<string[]>([''])
const connPageIndex = ref(0)
const connNextCursor = ref('')
const connHasMore = ref(false)
const topIps = ref<TopIpItem[]>([])
let connAbort: AbortController | null = null
let topIpsAbort: AbortController | null = null

const isMobile = ref(typeof window !== 'undefined' ? window.innerWidth < 768 : false)

function handleResize() {
  isMobile.value = window.innerWidth < 768
}

const AUDIT_ACTION_LABELS: Record<string, string> = {
  'auth.login': '登录',
  'auth.register': '首次注册',
  'auth.forgot': '申请重置码',
  'auth.reset': '重置密码',
  'auth.password': '修改密码',
  'auth.cli_reset': '命令行重置密码',
  'node.create': '新增节点',
  'node.update': '编辑节点',
  'node.delete': '删除节点',
  'node.reset_token': '重置节点 Token',
  'node.upgrade': '更新被控',
  'upgrade.start': '发起被控更新',
  'upgrade.batch': '批量更新被控',
  'upgrade.result': '被控更新结果',
  'upgrade.done': '被控更新完成',
  'upgrade.failed': '被控更新失败',
  'rule.create': '新增规则',
  'rule.update': '编辑规则',
  'rule.delete': '删除规则',
  'rule.toggle': '启停规则',
  'rule.reset_traffic': '清零流量',
  'health.failover': '目标故障转移',
  'backup.export': '导出备份',
  'backup.import': '导入恢复',
  'settings.panel': '修改面板设置',
  'settings.retention': '修改日志留存设置',
  'backup.auto.update': '修改自动备份配置',
  'backup.auto.run': '手动运行自动备份',
  'backup.auto.scheduled': '定时执行自动备份',
  'backup.auto.download': '下载自动备份',
  'backup.auto.delete': '删除自动备份',
  'logs.clear': '清理日志',
}

function formatAuditAction(action: string): string {
  return AUDIT_ACTION_LABELS[action] || action
}

const actionOptions = [
  { label: '全部操作类型', value: '' },
  { label: '登录', value: 'auth.login' },
  { label: '首次注册', value: 'auth.register' },
  { label: '修改密码', value: 'auth.password' },
  { label: '重置密码', value: 'auth.reset' },
  { label: '新增节点', value: 'node.create' },
  { label: '编辑节点', value: 'node.update' },
  { label: '删除节点', value: 'node.delete' },
  { label: '重置节点 Token', value: 'node.reset_token' },
  { label: '发起被控更新', value: 'upgrade.start' },
  { label: '被控更新结果', value: 'upgrade.result' },
  { label: '新增规则', value: 'rule.create' },
  { label: '编辑规则', value: 'rule.update' },
  { label: '删除规则', value: 'rule.delete' },
  { label: '启停规则', value: 'rule.toggle' },
  { label: '清零流量', value: 'rule.reset_traffic' },
  { label: '导出备份', value: 'backup.export' },
  { label: '导入恢复', value: 'backup.import' },
  { label: '修改面板设置', value: 'settings.panel' },
  { label: '修改日志留存设置', value: 'settings.retention' },
  { label: '修改自动备份配置', value: 'backup.auto.update' },
  { label: '手动运行自动备份', value: 'backup.auto.run' },
  { label: '定时执行自动备份', value: 'backup.auto.scheduled' },
  { label: '下载自动备份', value: 'backup.auto.download' },
  { label: '删除自动备份', value: 'backup.auto.delete' },
  { label: '清理日志', value: 'logs.clear' },
]

const auditRangeOptions = [
  { label: '近 24 小时', value: '24h' },
  { label: '近 7 天', value: '7d' },
  { label: '近 30 天', value: '30d' },
  { label: '近 90 天', value: '90d' },
]

const nodeOptions = computed(() =>
  nodes.value.map((n) => ({
    label: `${n.name}（${n.online ? '在线' : '离线'}）`,
    value: n.id,
  })),
)

const selectedNodeObj = computed(() => nodes.value.find((n) => n.id === nodeLogFilter.nodeId) || null)

const nodeSourceOptions = computed(() => {
  const list = [
    { label: selectedNodeObj.value?.core_mode === 'merged' ? '全部来源' : '被控日志', value: 0 },
  ]
  if (selectedNodeObj.value?.core_mode === 'merged') {
    return [...list, { label: '合并转发进程', value: -1 }]
  }
  const nodeRules = rules.value.filter((r) => r.node_id === nodeLogFilter.nodeId)
  for (const r of nodeRules) {
    list.push({ label: `规则 #${r.id} · ${r.name}`, value: r.id })
  }
  return list
})

const connNodeOptions = computed(() => [
  { label: '全部节点', value: 0 },
  ...nodes.value.map((n) => ({ label: n.name, value: n.id })),
])

const connRuleOptions = computed(() => {
  const list = rules.value.filter((r) => !connFilter.nodeId || r.node_id === connFilter.nodeId)
  return [
    { label: '全部规则', value: 0 },
    ...list.map((r) => ({ label: `${r.name}${r.conn_log === false ? ' (已关闭)' : ''}`, value: r.id })),
  ]
})

const selectedConnRuleDisabled = computed(() => {
  if (!connFilter.ruleId) return false
  const target = rules.value.find((r) => r.id === connFilter.ruleId)
  return Boolean(target && target.conn_log === false)
})

const maxIpCount = computed(() => Math.max(1, ...topIps.value.map((i) => i.count)))

function rangeToFrom(r: '24h' | '7d' | '30d' | '90d'): number {
  const now = Math.floor(Date.now() / 1000)
  const map = { '24h': 86400, '7d': 86400 * 7, '30d': 86400 * 30, '90d': 86400 * 90 }
  return now - map[r]
}

async function loadMeta() {
  try {
    const [n, r] = await Promise.all([nodesApi.list(), rulesApi.list()])
    nodes.value = n
    rules.value = r
    if (nodeLogFilter.nodeId === null && n.length > 0) {
      nodeLogFilter.nodeId = n[0].id
    }
  } catch {
    // ignore
  }
}

async function loadAudit() {
  auditLoading.value = true
  try {
    const res = await logsApi.audit({
      page: auditFilter.page,
      size: auditFilter.size,
      action: auditFilter.action || undefined,
      ip: auditFilter.ip.trim() || undefined,
      from: rangeToFrom(auditFilter.range),
    })
    auditItems.value = res.items || []
    auditTotal.value = res.total || 0
  } catch (err) {
    message.error(err instanceof Error ? err.message : '加载操作审计失败')
  } finally {
    auditLoading.value = false
  }
}

async function loadSystem(silent = false) {
  if (!silent) sysLoading.value = true
  try {
    sysLogs.value = await logsApi.system({
      level: sysFilter.level || undefined,
      limit: 500,
      q: sysFilter.q.trim() || undefined,
    })
  } catch (err) {
    if (!silent) message.error(err instanceof Error ? err.message : '加载系统日志失败')
  } finally {
    sysLoading.value = false
  }
}

async function loadNodeLogs() {
  const request = ++nodeRequest
  const { nodeId, ruleId, lines } = nodeLogFilter
  nodeOfflineError.value = ''
  nodeLogLines.value = []
  nodeLogLoading.value = Boolean(nodeId)
  if (!nodeId) return
  try {
    const res = await nodesApi.logs(nodeId, {
      rule_id: ruleId > 0 ? ruleId : undefined,
      source: ruleId === -1 ? 'core(merged)' : undefined,
      lines,
    })
    if (request === nodeRequest) nodeLogLines.value = res.lines || []
  } catch (err) {
    if (request !== nodeRequest) return
    if (err instanceof ApiError && err.status === 409) {
      nodeOfflineError.value = err.message
    } else {
      message.error(err instanceof Error ? err.message : '拉取节点日志失败')
    }
  } finally {
    if (request === nodeRequest) nodeLogLoading.value = false
  }
}

function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError'
}

async function loadConnectionDetails(cursor = '') {
  connAbort?.abort()
  const controller = new AbortController()
  connAbort = controller
  connLoading.value = true
  try {
    const detail = await logsApi.connections(
      {
        node_id: connFilter.nodeId || undefined,
        rule_id: connFilter.ruleId || undefined,
        ip: connFilter.ip.trim() || undefined,
        from: rangeToFrom(connFilter.range),
        cursor: cursor || undefined,
        size: connFilter.size,
      },
      controller.signal,
    )
    if (controller.signal.aborted) return
    connItems.value = detail.items || []
    connHasMore.value = Boolean(detail.has_more)
    connNextCursor.value = detail.next_cursor || ''
  } catch (err) {
    if (!isAbortError(err)) {
      message.error(err instanceof Error ? err.message : '加载连接日志失败')
    }
  } finally {
    if (connAbort === controller) connLoading.value = false
  }
}

async function loadTopIps() {
  topIpsAbort?.abort()
  const controller = new AbortController()
  topIpsAbort = controller
  topIpsLoading.value = true
  try {
    const tops = await logsApi.topIps(
      {
        node_id: connFilter.nodeId || undefined,
        ip: connFilter.ip.trim() || undefined,
        rule_id: connFilter.ruleId || undefined,
        range: connFilter.range,
        limit: 20,
      },
      controller.signal,
    )
    if (controller.signal.aborted) return
    topIps.value = tops || []
    mobileTopExpanded.value = false
  } catch (err) {
    if (!isAbortError(err)) {
      message.error(err instanceof Error ? err.message : '加载来源 IP 聚合失败')
    }
  } finally {
    if (topIpsAbort === controller) topIpsLoading.value = false
  }
}

function loadConnections() {
  connCursorStack.value = ['']
  connPageIndex.value = 0
  connNextCursor.value = ''
  connHasMore.value = false
  void loadConnectionDetails('')
  void loadTopIps()
}

function prevConnPage() {
  if (connPageIndex.value <= 0) return
  connPageIndex.value--
  const cursor = connCursorStack.value[connPageIndex.value] || ''
  void loadConnectionDetails(cursor)
}

function nextConnPage() {
  if (!connHasMore.value || !connNextCursor.value) return
  const nextIndex = connPageIndex.value + 1
  connCursorStack.value = [...connCursorStack.value.slice(0, nextIndex), connNextCursor.value]
  connPageIndex.value = nextIndex
  void loadConnectionDetails(connNextCursor.value)
}

function confirmClear(kind: 'audit' | 'connections') {
  const label = kind === 'audit' ? '操作审计日志' : '连接日志'
  const before = rangeToFrom(kind === 'audit' ? auditFilter.range : connFilter.range)
  dialog.warning({
    title: `清理${label}`,
    content: `将删除 ${formatTime(before)} 之前的全部${label}，不受其他筛选条件限制。该操作会记入审计。`,
    positiveText: '确认清理',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await logsApi.clear(kind, before)
        message.success(`已清理 ${result.deleted} 条${label}`)
        if (kind === 'audit') {
          auditFilter.page = 1
          loadAudit()
        } else {
          loadConnections()
        }
      } catch (err) {
        message.error(err instanceof Error ? err.message : '清理失败')
      }
    },
  })
}

async function copyNodeLogs() {
  const text = nodeLogLines.value
    .map((l) => `${formatTime(l.ts)} [${l.source}${l.rule_id ? ` #${l.rule_id}` : ''}] ${l.text}`)
    .join('\n')
  const ok = await copyText(text)
  if (ok) message.success('已复制节点日志')
  else message.error('复制失败')
}

function switchTab(tab: LogTab) {
  activeTab.value = tab
  router.replace({ query: { ...route.query, tab } })
  if (tab === 'audit') loadAudit()
  else if (tab === 'system') loadSystem()
  else if (tab === 'node') loadNodeLogs()
  else if (tab === 'connections') loadConnections()
}

function syncSysTimer() {
  if (sysTimer !== null) {
    clearInterval(sysTimer)
    sysTimer = null
  }
  if (activeTab.value === 'system' && sysFilter.autoRefresh) {
    sysTimer = window.setInterval(() => loadSystem(true), 5_000)
  }
}

watch([activeTab, () => sysFilter.autoRefresh], syncSysTimer)

watch(
  () => nodeLogFilter.nodeId,
  () => {
    nodeLogFilter.ruleId = 0
    if (ready && activeTab.value === 'node') loadNodeLogs()
  },
)

watch(() => connFilter.nodeId, () => {
  if (!connRuleOptions.value.some((option) => option.value === connFilter.ruleId)) connFilter.ruleId = 0
})

function queryID(raw: unknown): number {
  if (typeof raw !== 'string' || !/^[1-9]\d*$/.test(raw)) return 0
  const id = Number(raw)
  return Number.isSafeInteger(id) ? id : 0
}

onMounted(async () => {
  window.addEventListener('resize', handleResize)
  const qTab = route.query.tab as LogTab | undefined
  if (qTab && ['audit', 'system', 'node', 'connections'].includes(qTab)) activeTab.value = qTab
  const node = queryID(route.query.node_id)
  if (activeTab.value === 'connections') connFilter.nodeId = node
  else if (node) nodeLogFilter.nodeId = node
  await loadMeta()
  if (activeTab.value === 'connections') {
    const rule = queryID(route.query.rule_id)
    if (connRuleOptions.value.some((option) => option.value === rule)) connFilter.ruleId = rule
  }
  ready = true
  if (activeTab.value === 'audit') loadAudit()
  else if (activeTab.value === 'system') loadSystem()
  else if (activeTab.value === 'node') loadNodeLogs()
  else loadConnections()
  syncSysTimer()
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
  ready = false
  nodeRequest++
  connAbort?.abort()
  topIpsAbort?.abort()
  if (sysTimer !== null) clearInterval(sysTimer)
})

const auditTotalPages = computed(() => Math.max(1, Math.ceil(auditTotal.value / auditFilter.size)))

const auditColumns: DataTableColumns<AuditLogItem> = [
  {
    title: '时间',
    key: 'ts',
    width: 162,
    render: (row) => h('span', { class: 'mono', style: 'white-space: nowrap; font-size: 12px' }, formatTime(row.ts)),
  },
  { title: '用户', key: 'username', width: 92 },
  {
    title: '来源 IP',
    key: 'ip',
    width: 128,
    render: (row) => h(IpDetails, { ip: row.ip, geo: row.ip_geo }),
  },
  {
    title: '操作类型',
    key: 'action',
    width: 118,
    render: (row) =>
      h(NTag, { size: 'small', type: row.success ? 'info' : 'error', bordered: false, round: true }, () =>
        formatAuditAction(row.action),
      ),
  },
  {
    title: '对象',
    key: 'target',
    width: 110,
    render: (row) => h('span', { class: 'mono', style: 'font-size: 12px' }, row.target_id ? `${row.target_type} #${row.target_id}` : row.target_type || '-'),
  },
  {
    title: '详情',
    key: 'detail',
    minWidth: 240,
  },
  {
    title: '结果',
    key: 'success',
    width: 72,
    render: (row) => h(NTag, { size: 'small', type: row.success ? 'success' : 'error', bordered: false, round: true }, () => (row.success ? '成功' : '失败')),
  },
]

const connColumns: DataTableColumns<ConnLogItem> = [
  {
    title: '时间',
    key: 'ts',
    width: 162,
    render: (row) => h('span', { class: 'mono', style: 'white-space: nowrap; font-size: 12px' }, formatTime(row.ts)),
  },
  { title: '规则', key: 'rule_name', minWidth: 120, ellipsis: { tooltip: true } },
  { title: '节点', key: 'node_name', width: 110, ellipsis: { tooltip: true } },
  {
    title: '协议',
    key: 'proto',
    width: 74,
    render: (row) => h(NTag, { size: 'small', bordered: false }, () => row.proto.toUpperCase()),
  },
  {
    title: '来源 IP:端口',
    key: 'src',
    minWidth: 195,
    render: (row) => h(IpDetails, { ip: row.src_ip, port: row.src_port, geo: row.ip_geo }),
  },
]

const mobileTopExpanded = ref(false)
const visibleTopIps = computed(() =>
  isMobile.value && !mobileTopExpanded.value ? topIps.value.slice(0, 10) : topIps.value,
)

function formatAttrs(attrs?: Record<string, unknown>): string {
  if (!attrs) return ''
  return Object.entries(attrs)
    .map(([k, v]) => `${k}=${String(v)}`)
    .join(' ')
}
</script>

<template>
  <div class="page-header">
    <div>
      <h2 class="page-title">日志中心</h2>
      <div class="page-sub">操作审计、面板系统日志、节点运行日志与规则连接明细</div>
    </div>
  </div>

  <n-card size="small" class="fg-card">
    <div class="log-tabs">
      <button :class="['log-tab', { active: activeTab === 'audit' }]" @click="switchTab('audit')">操作审计</button>
      <button :class="['log-tab', { active: activeTab === 'system' }]" @click="switchTab('system')">系统日志</button>
      <button :class="['log-tab', { active: activeTab === 'node' }]" @click="switchTab('node')">节点日志</button>
      <button :class="['log-tab', { active: activeTab === 'connections' }]" @click="switchTab('connections')">连接日志</button>
    </div>

    <!-- TAB 1: AUDIT -->
    <div v-if="activeTab === 'audit'">
      <div class="filter-bar">
        <div class="filter-group">
          <n-select v-model:value="auditFilter.action" :options="actionOptions" size="small" style="width: 145px" />
          <n-input v-model:value="auditFilter.ip" size="small" clearable placeholder="按来源 IP 筛选" style="width: 160px" />
          <n-select v-model:value="auditFilter.range" :options="auditRangeOptions" size="small" style="width: 125px" />
          <n-button size="small" type="primary" secondary :loading="auditLoading" @click="auditFilter.page = 1; loadAudit()">
            查询
          </n-button>
        </div>
        <n-button size="small" type="error" secondary @click="confirmClear('audit')">清理历史审计</n-button>
      </div>

      <n-data-table
        v-if="!isMobile"
        :columns="auditColumns"
        :data="auditItems"
        :loading="auditLoading"
        :row-key="(row: AuditLogItem) => row.id"
        :scroll-x="960"
        size="small"
      />

      <n-spin v-else :show="auditLoading">
        <div v-if="auditItems.length > 0" class="audit-mobile-list">
          <div v-for="row in auditItems" :key="row.id" class="am-card">
            <div class="am-head">
              <div style="display: flex; gap: 6px; align-items: center">
                <n-tag size="tiny" :type="row.success ? 'info' : 'error'" :bordered="false" round>
                  {{ formatAuditAction(row.action) }}
                </n-tag>
                <n-tag size="tiny" :type="row.success ? 'success' : 'error'" :bordered="false" round>
                  {{ row.success ? '成功' : '失败' }}
                </n-tag>
              </div>
              <span class="mono am-ts">{{ formatTime(row.ts) }}</span>
            </div>
            <div class="am-detail">{{ row.detail || '-' }}</div>
            <div class="am-meta mono">
              <span>{{ row.username || '-' }}</span>
              <span>·</span>
              <IpDetails :ip="row.ip" :geo="row.ip_geo" />
              <template v-if="row.target_type">
                <span>·</span>
                <span>{{ row.target_id ? `${row.target_type} #${row.target_id}` : row.target_type }}</span>
              </template>
            </div>
          </div>
        </div>
        <n-empty v-else description="暂无审计日志" size="small" style="padding: 28px 0" />
      </n-spin>

      <div class="pager">
        <span>共 {{ auditTotal }} 条</span>
        <div class="pager-btns">
          <n-button size="tiny" :disabled="auditFilter.page <= 1" @click="auditFilter.page--; loadAudit()">上一页</n-button>
          <span class="mono">{{ auditFilter.page }} / {{ auditTotalPages }}</span>
          <n-button size="tiny" :disabled="auditFilter.page >= auditTotalPages" @click="auditFilter.page++; loadAudit()">下一页</n-button>
        </div>
      </div>
    </div>

    <!-- TAB 2: SYSTEM -->
    <div v-else-if="activeTab === 'system'">
      <div class="filter-bar">
        <div class="filter-group">
          <div class="fg-seg">
            <button :class="{ active: sysFilter.level === '' }" @click="sysFilter.level = ''; loadSystem()">全部</button>
            <button :class="{ active: sysFilter.level === 'info' }" @click="sysFilter.level = 'info'; loadSystem()">INFO</button>
            <button :class="{ active: sysFilter.level === 'warn' }" @click="sysFilter.level = 'warn'; loadSystem()">WARN</button>
            <button :class="{ active: sysFilter.level === 'error' }" @click="sysFilter.level = 'error'; loadSystem()">ERROR</button>
          </div>
          <n-input
            v-model:value="sysFilter.q"
            size="small"
            clearable
            placeholder="搜索日志关键字..."
            style="width: 210px"
            @keyup.enter="loadSystem()"
          />
          <n-button size="small" secondary :loading="sysLoading" @click="loadSystem()">查询</n-button>
        </div>
        <div class="filter-group">
          <span style="font-size: 12.5px; color: var(--fg-text-2)">自动刷新 (5s)</span>
          <n-switch v-model:value="sysFilter.autoRefresh" size="small" />
        </div>
      </div>

      <n-spin :show="sysLoading">
        <div v-if="sysLogs.length > 0" class="fg-terminal">
          <div v-for="(item, idx) in sysLogs" :key="idx" class="log-line">
            <span class="log-ts">{{ formatTime(item.ts) }}</span>
            <span :class="['lvl', `lvl-${item.level.toLowerCase()}`]">{{ item.level.toUpperCase() }}</span>
            <span class="log-msg">{{ item.msg }}</span>
            <span v-if="item.attrs && Object.keys(item.attrs).length" class="log-attrs">{{ formatAttrs(item.attrs) }}</span>
          </div>
        </div>
        <n-empty v-else description="暂无匹配的系统日志" size="small" style="padding: 36px 0" />
      </n-spin>
    </div>

    <!-- TAB 3: NODE -->
    <div v-else-if="activeTab === 'node'">
      <div class="filter-bar">
        <div class="filter-group">
          <n-select
            v-model:value="nodeLogFilter.nodeId"
            :options="nodeOptions"
            size="small"
            placeholder="选择节点"
            style="width: 195px"
          />
          <n-select
            v-model:value="nodeLogFilter.ruleId"
            :options="nodeSourceOptions"
            size="small"
            style="width: 195px"
            @update:value="loadNodeLogs()"
          />
          <n-select
            v-model:value="nodeLogFilter.lines"
            :options="[
              { label: '50 行', value: 50 },
              { label: '100 行', value: 100 },
              { label: '200 行', value: 200 },
            ]"
            size="small"
            style="width: 100px"
            @update:value="loadNodeLogs()"
          />
        </div>
        <div class="filter-group">
          <n-button size="small" secondary :loading="nodeLogLoading" @click="loadNodeLogs()">
            <template #icon><SvgIcon name="refresh" :size="14" /></template>
            刷新
          </n-button>
          <n-button size="small" type="primary" secondary :disabled="nodeLogLines.length === 0" @click="copyNodeLogs">
            <template #icon><SvgIcon name="copy" :size="14" /></template>
            复制
          </n-button>
        </div>
      </div>

      <n-spin :show="nodeLogLoading">
        <div v-if="nodeOfflineError" class="offline-box">
          <strong>节点当前离线</strong>
          <p>{{ nodeOfflineError }}</p>
        </div>
        <div v-else-if="nodeLogLines.length > 0" class="fg-terminal">
          <div v-for="(line, idx) in nodeLogLines" :key="idx" class="log-line">
            <span class="log-ts">{{ formatTime(line.ts) }}</span>
            <span :class="['lvl', line.source === 'agent' ? 'src-agent' : 'src-core']">
              {{ line.source === 'agent' ? 'fwd-agent' : line.source === 'core(merged)' ? 'core(合并)' : `core #${line.rule_id}` }}
            </span>
            <span class="log-msg">{{ line.text }}</span>
          </div>
        </div>
        <n-empty v-else description="暂无节点运行日志" size="small" style="padding: 36px 0" />
      </n-spin>
    </div>

    <!-- TAB 4: CONNECTIONS -->
    <div v-else>
      <n-alert v-if="selectedConnRuleDisabled" type="warning" :bordered="false" style="margin-bottom: 14px">
        当前所选规则已关闭连接日志，如需继续统计来源 IP，请在「转发规则」编辑该规则并开启「记录连接日志」。
      </n-alert>

      <div class="filter-bar">
        <div class="filter-group">
          <n-select v-model:value="connFilter.nodeId" :options="connNodeOptions" size="small" style="width: 145px" />
          <n-select v-model:value="connFilter.ruleId" :options="connRuleOptions" size="small" style="width: 175px" />
          <n-input v-model:value="connFilter.ip" size="small" clearable placeholder="来源 IP 筛选" style="width: 155px" @keyup.enter="loadConnections()" />
          <n-select
            v-model:value="connFilter.range"
            :options="[
              { label: '近 24 小时', value: '24h' },
              { label: '近 7 天', value: '7d' },
            ]"
            size="small"
            style="width: 120px"
          />
          <n-button size="small" type="primary" secondary :loading="connLoading" @click="loadConnections()">
            查询
          </n-button>
        </div>
        <n-button size="small" type="error" secondary @click="confirmClear('connections')">清理连接日志</n-button>
      </div>

      <div class="conn-grid">
        <div :class="['top-ip-wrap', { 'has-items': topIps.length > 0 }]">
          <div class="top-ip-card">
            <div class="top-ip-head">
              <strong>来源 IP 聚合 Top</strong>
              <n-tag size="tiny" :bordered="false">{{ connFilter.range === '24h' ? '近 24 小时' : '近 7 天' }}</n-tag>
            </div>
            <n-spin :show="topIpsLoading">
              <div v-if="topIps.length > 0" class="top-ip-list">
                <div v-for="item in visibleTopIps" :key="item.ip" class="ip-item">
                  <div class="ip-top">
                    <div class="ip-info">
                      <IpDetails :ip="item.ip" :geo="item.ip_geo" />
                    </div>
                    <span class="mono ip-count">{{ item.count.toLocaleString('en-US') }} 次</span>
                  </div>
                  <div class="ip-bar">
                    <i :style="{ width: `${Math.max(6, Math.round((item.count / maxIpCount) * 100))}%` }" />
                  </div>
                  <div class="ip-last">最后连接：{{ formatTime(item.last_seen) }}</div>
                </div>
                <div v-if="isMobile && topIps.length > 10" class="top-ip-more">
                  <n-button text type="primary" size="tiny" @click="mobileTopExpanded = !mobileTopExpanded">
                    {{ mobileTopExpanded ? '收起' : `展开全部（共 ${topIps.length} 条）` }}
                  </n-button>
                </div>
              </div>
              <n-empty v-else description="暂无连接记录" size="small" style="padding: 24px 0" />
            </n-spin>
          </div>
        </div>

        <div style="min-width: 0">
          <n-data-table
            v-if="!isMobile"
            :columns="connColumns"
            :data="connItems"
            :loading="connLoading"
            :row-key="(row: ConnLogItem) => row.id"
            :scroll-x="700"
            size="small"
          />
          <n-spin v-else :show="connLoading">
            <div v-if="connItems.length" class="audit-mobile-list">
              <div v-for="row in connItems" :key="row.id" class="am-card">
                <div class="am-head">
                  <n-tag size="tiny" :bordered="false">{{ row.proto.toUpperCase() }}</n-tag>
                  <span class="mono am-ts">{{ formatTime(row.ts) }}</span>
                </div>
                <div class="am-detail">{{ row.node_name }} / {{ row.rule_name }}</div>
                <IpDetails :ip="row.src_ip" :port="row.src_port" :geo="row.ip_geo" />
              </div>
            </div>
            <n-empty v-else description="暂无连接记录" size="small" style="padding: 24px 0" />
          </n-spin>
          <div class="pager">
            <span>本页 {{ connItems.length }} 条</span>
            <div class="pager-btns">
              <n-button size="tiny" :disabled="connPageIndex <= 0 || connLoading" @click="prevConnPage">上一页</n-button>
              <span class="mono">第 {{ connPageIndex + 1 }} 页</span>
              <n-button size="tiny" :disabled="!connHasMore || connLoading" @click="nextConnPage">下一页</n-button>
            </div>
          </div>
        </div>
      </div>
    </div>
  </n-card>
</template>

<style scoped>
.log-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  border-bottom: 1px solid var(--fg-border);
  margin-bottom: 16px;
}

.log-tab {
  border: 0;
  border-bottom: 2px solid transparent;
  background: transparent;
  color: var(--fg-text-2);
  padding: 8px 14px;
  font-size: 13.5px;
  font-weight: 500;
  cursor: pointer;
  margin-bottom: -1px;
  transition: all 0.15s;
}

.log-tab:hover {
  color: var(--fg-text);
}

.log-tab.active {
  color: var(--fg-primary);
  border-bottom-color: var(--fg-primary);
  font-weight: 600;
}

.filter-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 14px;
}

.filter-group {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.pager {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding-top: 12px;
  font-size: 12.5px;
  color: var(--fg-text-2);
}

.pager-btns {
  display: flex;
  align-items: center;
  gap: 8px;
}

.log-line {
  display: flex;
  align-items: baseline;
  gap: 10px;
  padding: 3px 0;
  border-bottom: 1px solid rgba(255, 255, 255, 0.04);
  white-space: pre-wrap;
  word-break: break-word;
}

.log-line:last-child {
  border-bottom: 0;
}

.log-ts {
  color: var(--fg-term-muted);
  flex-shrink: 0;
  font-size: 11.5px;
}

.lvl {
  font-size: 10.5px;
  font-weight: 700;
  padding: 1px 6px;
  border-radius: 4px;
  flex-shrink: 0;
}

.lvl-info {
  background: rgba(56, 189, 248, 0.16);
  color: #38bdf8;
}

.lvl-warn {
  background: rgba(251, 191, 36, 0.18);
  color: #fbbf24;
}

.lvl-error {
  background: rgba(248, 113, 113, 0.2);
  color: #f87171;
}

.src-agent {
  background: rgba(16, 185, 129, 0.18);
  color: #34d399;
}

.src-core {
  background: rgba(129, 140, 248, 0.2);
  color: #a5b4fc;
}

.log-msg {
  color: #f1f5f9;
}

.log-attrs {
  color: #94a3b8;
  font-size: 11.5px;
}

.term-foot {
  margin-top: 8px;
  font-size: 12px;
  color: var(--fg-text-3);
}

.offline-box {
  padding: 40px 20px;
  text-align: center;
  background: var(--fg-surface-2);
  border: 1px dashed var(--fg-border);
  border-radius: 10px;
  color: var(--fg-text-2);
}

.offline-box strong {
  display: block;
  font-size: 14.5px;
  color: var(--fg-text);
  margin-bottom: 6px;
}

.offline-box p {
  margin: 0;
  font-size: 12.5px;
}

.conn-grid {
  display: grid;
  grid-template-columns: 300px minmax(0, 1fr);
  gap: 16px;
  align-items: stretch;
}

.top-ip-wrap {
  position: relative;
  min-width: 0;
}

.top-ip-wrap.has-items {
  min-height: 460px;
}

.top-ip-card {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  max-height: 100%;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--fg-border);
  border-radius: 10px;
  padding: 14px;
  background: var(--fg-surface-2);
  min-width: 0;
  overflow: hidden;
}

.top-ip-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 10px;
  font-size: 13.5px;
  flex-shrink: 0;
}

.top-ip-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding-right: 4px;
}

.top-ip-more {
  padding-top: 8px;
  text-align: center;
}

.ip-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 0;
  border-bottom: 1px solid var(--fg-border-subtle);
}

.ip-item:last-child {
  border-bottom: 0;
  padding-bottom: 0;
}

.ip-top {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 8px;
  font-size: 12.5px;
}

.ip-info {
  min-width: 0;
  flex: 1;
  overflow: hidden;
}

.ip-count {
  color: var(--fg-primary);
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
  margin-left: 8px;
}

.ip-bar {
  height: 5px;
  border-radius: 99px;
  background: var(--fg-surface);
  overflow: hidden;
}

.ip-bar > i {
  display: block;
  height: 100%;
  background: var(--fg-primary-grad);
  border-radius: 99px;
}

.ip-last {
  font-size: 11px;
  color: var(--fg-text-3);
}

.audit-mobile-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.am-card {
  padding: 12px;
  border-radius: 10px;
  border: 1px solid var(--fg-border);
  background: var(--fg-surface-2);
}

.am-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.am-ts {
  font-size: 11.5px;
  color: var(--fg-text-3);
}

.am-detail {
  margin-top: 8px;
  font-size: 13px;
  line-height: 1.5;
  word-break: break-word;
}

.am-meta {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--fg-border-subtle);
  font-size: 11.5px;
  color: var(--fg-text-2);
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

@media (max-width: 1100px) {
  .conn-grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .top-ip-wrap.has-items {
    min-height: 0;
  }

  .top-ip-card {
    position: static;
    max-height: none;
  }

  .top-ip-list {
    overflow-y: visible;
    padding-right: 0;
  }
}

@media (max-width: 640px) {
  .filter-group {
    width: 100%;
  }

  .filter-group > :deep(.n-select),
  .filter-group > :deep(.n-input) {
    flex: 1 1 135px;
    width: auto !important;
  }
}

@media (max-width: 780px) {
  .log-line {
    flex-wrap: wrap;
    gap: 6px;
  }
}
</style>
