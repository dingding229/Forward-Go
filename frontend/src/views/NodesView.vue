<script setup lang="ts">
import NodeIpCell from '@/components/NodeIpCell.vue'
import { computed, h, onMounted, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { NButton, NDropdown, NSpace, NTag, NTooltip, useDialog, useMessage, type DataTableColumns, type DropdownOption } from 'naive-ui'
import { nodesApi, systemApi } from '@/api'
import { formatBytes, formatRelativeTime, formatTime, formatUpgradeFailReason } from '@/utils/format'
import type { NodeItem, SystemInfo } from '@/types/api'
import NodeFormModal from '@/components/NodeFormModal.vue'
import NodeInstallModal from '@/components/NodeInstallModal.vue'
import NodeUpgradeModal from '@/components/NodeUpgradeModal.vue'
import SvgIcon from '@/components/SvgIcon.vue'

const router = useRouter()
const message = useMessage()
const dialog = useDialog()

const nodes = ref<NodeItem[]>([])
const sysInfo = ref<SystemInfo | null>(null)
const loading = ref(false)

const formModalOpen = ref(false)
const editingNode = ref<NodeItem | null>(null)

const installModalOpen = ref(false)
const installNodeId = ref<number | null>(null)
const installNodeName = ref('')

const upgradeModalOpen = ref(false)
const upgradeModalMode = ref<'single' | 'batch'>('single')
const upgradeTargetNode = ref<NodeItem | null>(null)
const batchUpgradeIDs = ref<number[]>([])

const viewportWidth = ref(typeof window !== 'undefined' ? window.innerWidth : 1440)
const isMobile = computed(() => viewportWidth.value < 768)
let timer: number | null = null

const highRulePerRuleNodes = computed(() =>
  nodes.value.filter((n) => n.rule_count > 100 && (n.core_mode || 'per_rule') === 'per_rule'),
)

const upgradeableNodes = computed(() =>
  nodes.value.filter(
    (n) =>
      n.online &&
      n.upgrade_available &&
      !['pending', 'downloading', 'installing'].includes(n.upgrade?.state || ''),
  ),
)

const hasActiveUpgrade = computed(() =>
  nodes.value.some((n) => ['pending', 'downloading', 'installing'].includes(n.upgrade?.state || '')),
)

function handleResize() {
  viewportWidth.value = window.innerWidth
}

function scheduleNextPoll() {
  if (timer !== null) clearTimeout(timer)
  const delay = hasActiveUpgrade.value ? 3_000 : 10_000
  timer = window.setTimeout(async () => {
    await loadNodes(true)
    scheduleNextPoll()
  }, delay)
}

async function loadNodes(silent = false) {
  if (!silent) loading.value = true
  try {
    nodes.value = await nodesApi.list()
  } catch (err) {
    if (!silent) {
      message.error(err instanceof Error ? err.message : '加载节点列表失败')
    }
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  window.addEventListener('resize', handleResize)
  systemApi.info().then((info) => (sysInfo.value = info)).catch(() => {})
  await loadNodes()
  scheduleNextPoll()
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
  if (timer !== null) clearTimeout(timer)
})

function openCreate() {
  editingNode.value = null
  formModalOpen.value = true
}

function openEdit(node: NodeItem) {
  editingNode.value = node
  formModalOpen.value = true
}

function openInstall(node: NodeItem) {
  installNodeId.value = node.id
  installNodeName.value = node.name
  installModalOpen.value = true
}

function openLogs(node: NodeItem) {
  router.push({ path: '/logs', query: { tab: 'node', node_id: String(node.id) } })
}

function handleNodeSaved(node: NodeItem, isCreate: boolean) {
  loadNodes(true)
  if (isCreate) {
    openInstall(node)
  }
}

function openSingleUpgrade(node: NodeItem) {
  upgradeModalMode.value = 'single'
  upgradeTargetNode.value = node
  upgradeModalOpen.value = true
}

function openBatchUpgrade() {
  if (upgradeableNodes.value.length === 0) return
  batchUpgradeIDs.value = upgradeableNodes.value.map((node) => node.id)
  upgradeModalMode.value = 'batch'
  upgradeTargetNode.value = null
  upgradeModalOpen.value = true
}

async function handleUpgraded() {
  await loadNodes(true)
  scheduleNextPoll()
}

function confirmResetToken(node: NodeItem) {
  dialog.warning({
    title: '重置节点 Token',
    content: `确认重置节点「${node.name}」的 Token 吗？旧的 fwd-agent 连接将立即断开，需重新执行安装命令更新 Token。`,
    positiveText: '确认重置',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const updated = await nodesApi.resetToken(node.id)
        message.success('Token 已重置')
        loadNodes(true)
        openInstall(updated)
      } catch (err) {
        message.error(err instanceof Error ? err.message : '重置 Token 失败')
      }
    },
  })
}

function confirmDelete(node: NodeItem) {
  dialog.error({
    title: '删除节点',
    content: `确认删除节点「${node.name}」吗？该节点下的所有转发规则与流量记录将一并删除且无法恢复。`,
    positiveText: '确认删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await nodesApi.remove(node.id)
        message.success('节点已删除')
        loadNodes(true)
      } catch (err) {
        message.error(err instanceof Error ? err.message : '删除失败')
      }
    },
  })
}

function renderUpgradeBadge(row: NodeItem) {
  const state = row.upgrade?.state
  if (state === 'pending') {
    return h(NTag, { size: 'tiny', type: 'info', bordered: false, round: true }, () => '排队中')
  }
  if (state === 'downloading') {
    return h(NTag, { size: 'tiny', type: 'info', bordered: false, round: true }, () => '下载中')
  }
  if (state === 'installing') {
    return h(NTag, { size: 'tiny', type: 'info', bordered: false, round: true }, () => '安装重启中')
  }
  if (state === 'failed' && row.upgrade_available) {
    const reason = formatUpgradeFailReason(row.upgrade?.msg)
    const tag = h(NTag, { size: 'tiny', type: 'error', bordered: false, round: true }, () =>
      reason.includes('签名') ? '验签失败' : '更新失败',
    )
    return h(NTooltip, {}, { trigger: () => tag, default: () => reason })
  }
  if (row.online && row.upgrade_available) {
    return h(NTag, { size: 'tiny', type: 'warning', bordered: false, round: true }, () => '可更新')
  }
  if (row.online && row.agent_version) {
    return h(NTag, { size: 'tiny', type: 'success', bordered: false, round: true }, () => '最新')
  }
  return null
}

const hasAnyUpgradeAction = computed(() =>
  nodes.value.some((row) => row.online && row.upgrade_available),
)

const moreOptions: DropdownOption[] = [
  { label: '安装', key: 'install' },
  { label: '编辑', key: 'edit' },
  { label: '重置', key: 'reset' },
  { type: 'divider', key: 'd1' },
  { label: () => h('span', { style: 'color: var(--fg-err)' }, '删除'), key: 'delete' },
]

function handleMoreAction(key: string | number, row: NodeItem) {
  if (key === 'install') openInstall(row)
  else if (key === 'edit') openEdit(row)
  else if (key === 'reset') confirmResetToken(row)
  else if (key === 'delete') confirmDelete(row)
}

const columns = computed<DataTableColumns<NodeItem>>(() => {
  const vw = viewportWidth.value
  const nameWidth = vw >= 1600 ? 196 : vw >= 1400 ? 172 : 114
  const ipWidth = vw >= 1600 ? 148 : vw >= 1400 ? 142 : 118
  return [
  {
    title: '名称',
    key: 'name',
    width: nameWidth,
    render(row) {
      const btn = h(
        NButton,
        {
          text: true,
          type: 'primary',
          style: 'font-weight: 600; max-width: 100%',
          onClick: () => router.push(`/nodes/${row.id}`),
        },
        { default: () => h('span', { class: 'nowrap-ellipsis' }, row.name) },
      )
      return h('div', { style: 'min-width: 0' }, [
        h(NTooltip, {}, { trigger: () => btn, default: () => (row.remark ? `${row.name}（${row.remark}）` : row.name) }),
        row.remark
          ? h('div', { class: 'nowrap-ellipsis', style: 'display: block; font-size: 11.5px; color: var(--fg-text-3); margin-top: 2px' }, row.remark)
          : null,
      ])
    },
  },
  {
    title: '状态',
    key: 'online',
    width: 58,
    render(row) {
      return h('span', { style: 'white-space: nowrap' }, [
        h('span', { class: ['status-dot', row.online ? 'online' : 'offline'] }),
        row.online ? '在线' : '离线',
      ])
    },
  },
  {
    title: 'IP',
    key: 'ip',
    width: ipWidth,
    render: (row) => h(NodeIpCell, { node: row, trigger: 'hover' }),
  },
  {
    title: 'CPU / 内存',
    key: 'sys',
    minWidth: 102,
    render(row) {
      if (!row.sys || !row.sys.mem_total) return '-'
      const memPct = Math.round((row.sys.mem_used / row.sys.mem_total) * 100)
      return h('div', { class: 'mono', style: 'font-size: 12px; white-space: nowrap' }, [
        h('span', { class: 'fg-bar-track', style: 'width: 24px; margin-right: 4px' }, [
          h('span', { class: ['fg-bar-fill', memPct >= 75 ? 'warn' : ''], style: `width: ${Math.min(memPct, 100)}%` }),
        ]),
        `${row.sys.cpu.toFixed(1)}%/${memPct}%`,
      ])
    },
  },
  {
    title: '被控版本',
    key: 'agent_version',
    minWidth: 100,
    render(row) {
      const ver = row.agent_version || '-'
      const badge = renderUpgradeBadge(row)
      return h('div', { style: 'display:flex;align-items:center;gap:4px;white-space:nowrap' }, [
        h(
          NTooltip,
          {},
          {
            trigger: () => h('span', { class: 'mono', style: 'font-size: 12px' }, ver),
            default: () => `fwd-agent: ${row.agent_version || '-'} / fwd-core: ${row.core_version || '-'}`,
          },
        ),
        badge,
      ])
    },
  },
  {
    title: '模式 / 进程',
    key: 'core_mode',
    minWidth: 90,
    render(row) {
      const merged = row.core_mode === 'merged'
      const procs = row.sys?.core_procs
      const rss = row.sys?.core_rss
      const procText = procs != null ? `${procs}进程${rss ? `·${formatBytes(rss)}` : ''}` : ''
      return h('div', { style: 'display:flex;flex-direction:column;gap:2px;white-space:nowrap' }, [
        h(NTag, { size: 'tiny', type: merged ? 'info' : 'default', bordered: false, style: 'width:fit-content' }, () =>
          merged ? '合并' : '独立',
        ),
        procText ? h('span', { class: 'mono', style: 'font-size:11px;color:var(--fg-text-3)' }, procText) : null,
      ])
    },
  },
  {
    title: '规则',
    key: 'rule_count',
    width: 48,
    render: (row) => h('span', { class: 'mono' }, row.rule_count),
  },
  {
    title: '累计流量',
    key: 'traffic',
    minWidth: 90,
    render(row) {
      return h('div', { class: 'mono', style: 'font-size: 11.5px; line-height: 1.45; white-space: nowrap' }, [
        h('div', `↑ ${formatBytes(row.traffic_up)}`),
        h('div', `↓ ${formatBytes(row.traffic_down)}`),
      ])
    },
  },
  {
    title: '最后在线',
    key: 'last_seen',
    minWidth: 82,
    render(row) {
      if (!row.last_seen) return '-'
      return h(
        NTooltip,
        {},
        {
          trigger: () => h('span', { style: 'white-space: nowrap; font-size: 12px' }, formatRelativeTime(row.last_seen)),
          default: () => formatTime(row.last_seen),
        },
      )
    },
  },
  {
    title: '操作',
    key: 'actions',
    width: hasAnyUpgradeAction.value ? 136 : 104,
    fixed: isMobile.value ? undefined : 'right',
    render(row) {
      const isBusy = ['pending', 'downloading', 'installing'].includes(row.upgrade?.state || '')
      const canUpgrade = row.online && row.upgrade_available
      return h(NSpace, { size: 2, wrap: false }, () => [
        canUpgrade
          ? h(
              NButton,
              {
                size: 'tiny',
                type: 'primary',
                secondary: true,
                loading: isBusy,
                style: 'padding: 0 5px',
                onClick: () => openSingleUpgrade(row),
              },
              () => (row.upgrade?.state === 'failed' ? '重试' : '更新'),
            )
          : null,
        h(NButton, { size: 'tiny', quaternary: true, type: 'primary', style: 'padding: 0 4px', onClick: () => openLogs(row) }, () => '日志'),
        h(
          NDropdown,
          {
            trigger: 'click',
            placement: 'bottom-end',
            options: moreOptions,
            onSelect: (key: string | number) => handleMoreAction(key, row),
          },
          {
            default: () =>
              h(NButton, { size: 'tiny', quaternary: true, style: 'padding: 0 4px' }, () => '更多 ▾'),
          },
        ),
      ])
    },
  },
]
})

const tableScrollX = computed(() =>
  columns.value.reduce((sum, col) => {
    const c = col as { width?: number; minWidth?: number }
    const w = Number(c.width ?? c.minWidth ?? 100)
    return sum + (Number.isFinite(w) ? w : 100)
  }, 0),
)
</script>

<template>
  <div class="page-header">
    <div>
      <h2 class="page-title">节点管理</h2>
      <div v-if="sysInfo" class="page-sub">
        面板内置被控版本 <span class="mono">fwd-agent {{ sysInfo.agent_version || '-' }} / fwd-core {{ sysInfo.core_version || '-' }}</span>
      </div>
    </div>
    <n-space :size="8" wrap>
      <n-button
        v-if="upgradeableNodes.length > 0"
        size="small"
        type="warning"
        secondary
        @click="openBatchUpgrade"
      >
        <template #icon><SvgIcon name="upgrade" :size="14" /></template>
        批量更新 ({{ upgradeableNodes.length }})
      </n-button>
      <n-button size="small" secondary :loading="loading" @click="loadNodes()">
        <template #icon><SvgIcon name="refresh" :size="14" /></template>
        刷新
      </n-button>
      <n-button size="small" type="primary" @click="openCreate">
        <template #icon><SvgIcon name="plus" :size="14" /></template>
        新增节点
      </n-button>
    </n-space>
  </div>

  <n-alert
    v-if="highRulePerRuleNodes.length > 0"
    type="warning"
    :bordered="false"
    style="margin-bottom: 14px"
  >
    节点 {{ highRulePerRuleNodes.map((n) => `「${n.name}」`).join('、') }} 规则数已超过 100 且处于「独立进程」模式，建议在编辑节点中切换为「合并为单进程」模式以显著降低内存占用。
  </n-alert>

  <n-card v-if="!isMobile" size="small" class="fg-card">
    <n-data-table
      class="nodes-table"
      :columns="columns"
      :data="nodes"
      :loading="loading"
      :row-key="(row: NodeItem) => row.id"
      :scroll-x="tableScrollX"
      table-layout="fixed"
      size="small"
    />
  </n-card>

  <n-spin v-else :show="loading">
    <div v-if="nodes.length > 0" class="mobile-list">
      <n-card v-for="row in nodes" :key="row.id" size="small" class="fg-card mobile-card">
        <div class="mc-head">
          <div class="mc-title-wrap" @click="router.push(`/nodes/${row.id}`)">
            <span :class="['status-dot', row.online ? 'online' : 'offline']" />
            <span class="mc-name">{{ row.name }}</span>
          </div>
          <div class="mc-tags">
            <n-tag size="tiny" :type="row.core_mode === 'merged' ? 'info' : 'default'" :bordered="false">
              {{ row.core_mode === 'merged' ? '合并' : '独立' }}
            </n-tag>
            <n-tag v-if="row.upgrade?.state === 'failed' && row.upgrade_available" size="tiny" type="error" :bordered="false" round>
              {{ formatUpgradeFailReason(row.upgrade.msg).includes('签名') ? '验签失败' : '更新失败' }}
            </n-tag>
            <n-tag v-else-if="row.online && row.upgrade_available" size="tiny" type="warning" :bordered="false" round>
              可更新
            </n-tag>
            <n-tag v-else-if="row.online && row.agent_version" size="tiny" type="success" :bordered="false" round>
              最新
            </n-tag>
          </div>
        </div>

        <div v-if="row.remark" class="mc-remark">{{ row.remark }}</div>

        <div class="mc-grid mono">
          <div><span class="mc-k">IP</span><NodeIpCell :node="row" trigger="click" /></div>
          <div><span class="mc-k">版本</span><span>{{ row.agent_version || '-' }}</span></div>
          <div>
            <span class="mc-k">CPU/内存</span>
            <span>{{ row.sys && row.sys.mem_total ? `${row.sys.cpu.toFixed(1)}% / ${Math.round((row.sys.mem_used / row.sys.mem_total) * 100)}%` : '-' }}</span>
          </div>
          <div>
            <span class="mc-k">规则/进程</span>
            <span>{{ row.rule_count }} 条{{ row.sys?.core_procs != null ? ` · ${row.sys.core_procs}进程` : '' }}</span>
          </div>
          <div><span class="mc-k">上行</span><span>↑ {{ formatBytes(row.traffic_up) }}</span></div>
          <div><span class="mc-k">下行</span><span>↓ {{ formatBytes(row.traffic_down) }}</span></div>
        </div>

        <div class="mc-actions">
          <n-button
            v-if="row.online && row.upgrade_available"
            size="tiny"
            type="primary"
            secondary
            :loading="['pending', 'downloading', 'installing'].includes(row.upgrade?.state || '')"
            @click="openSingleUpgrade(row)"
          >
            {{ row.upgrade?.state === 'failed' ? '重试更新' : '更新' }}
          </n-button>
          <n-button size="tiny" secondary type="primary" @click="openLogs(row)">日志</n-button>
          <n-button size="tiny" secondary @click="openInstall(row)">安装</n-button>
          <n-button size="tiny" secondary @click="openEdit(row)">编辑</n-button>
          <n-button size="tiny" secondary type="warning" @click="confirmResetToken(row)">重置</n-button>
          <n-button size="tiny" secondary type="error" @click="confirmDelete(row)">删除</n-button>
        </div>
      </n-card>
    </div>
    <n-empty v-else description="暂无节点" size="small" style="padding: 36px 0" />
  </n-spin>

  <NodeFormModal v-model:show="formModalOpen" :node="editingNode" @saved="handleNodeSaved" />
  <NodeInstallModal v-model:show="installModalOpen" :node-id="installNodeId" :node-name="installNodeName" />
  <NodeUpgradeModal
    v-model:show="upgradeModalOpen"
    :mode="upgradeModalMode"
    :node="upgradeTargetNode"
    :batch-ids="batchUpgradeIDs"
    :target-version="sysInfo?.agent_version"
    @upgraded="handleUpgraded"
  />
</template>

<style scoped>
.nodes-table :deep(.n-data-table-th) {
  padding: 8px 8px;
  white-space: nowrap;
}

.nodes-table :deep(.n-data-table-td) {
  padding: 8px 8px;
}

.mobile-list {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.mc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.mc-title-wrap {
  display: flex;
  align-items: center;
  min-width: 0;
  cursor: pointer;
}

.mc-name {
  font-weight: 600;
  font-size: 14.5px;
  color: var(--fg-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-tags {
  display: flex;
  gap: 4px;
  flex-shrink: 0;
}

.mc-remark {
  font-size: 12px;
  color: var(--fg-text-3);
  margin-top: 4px;
}

.mc-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 6px 12px;
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px solid var(--fg-border-subtle);
  font-size: 12px;
}

.mc-grid > div {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.mc-k {
  color: var(--fg-text-3);
  font-family: inherit;
  flex-shrink: 0;
}

.mc-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px solid var(--fg-border-subtle);
}
</style>
