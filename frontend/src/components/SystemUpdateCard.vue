<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useDialog, useMessage } from 'naive-ui'
import { systemApi } from '@/api'
import { formatTime } from '@/utils/format'
import type { SystemUpdateStatus } from '@/types/api'
import SvgIcon from '@/components/SvgIcon.vue'

const emit = defineEmits<{
  updated: []
}>()

const message = useMessage()
const dialog = useDialog()

const status = ref<SystemUpdateStatus | null>(null)
const loading = ref(false)
const checking = ref(false)
const savingAuto = ref(false)
const applying = ref(false)
const restartTimeoutError = ref('')

const UPGRADE_ACTIVE_STATES = ['downloading', 'verifying', 'ready', 'restarting']

let pollTimer: number | null = null
let restartTimer: number | null = null
let restartDeadline = 0
let expectedVersion = ''
let previousVersion = ''
let upgradeTriggered = false

const isInProgress = computed(() =>
  !restartTimeoutError.value &&
  ['checking', 'downloading', 'verifying', 'ready', 'restarting'].includes(status.value?.state || ''),
)

const stateLabel = computed(() => {
  const s = status.value?.state
  if (s === 'checking') return '检查更新中...'
  if (s === 'downloading') return `下载更新中 ${Math.round(status.value?.progress || 0)}%`
  if (s === 'verifying') return '正在校验官方签名...'
  if (s === 'ready') return '已就绪，准备重启面板...'
  if (s === 'restarting') return '面板重启中，正在等待恢复（约几十秒）...'
  if (s === 'failed') return '升级失败'
  return ''
})

function clearTimers() {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
  if (restartTimer !== null) {
    clearTimeout(restartTimer)
    restartTimer = null
  }
}

function resetUpgradeTracking() {
  upgradeTriggered = false
  expectedVersion = ''
  previousVersion = ''
}

function hasUpgradeContext(): boolean {
  return upgradeTriggered || Boolean(previousVersion || expectedVersion)
}

function isVersionUpgraded(currentVer?: string | null): boolean {
  const ver = (currentVer || '').trim()
  if (!ver) return false
  return Boolean(
    (expectedVersion && ver === expectedVersion) ||
      (previousVersion && ver !== previousVersion),
  )
}

function finishUpgradeSuccess(newVersion: string) {
  resetUpgradeTracking()
  clearTimers()
  message.success(`面板已升级至 ${newVersion}，即将刷新页面`)
  window.setTimeout(() => window.location.reload(), 600)
}

function finishUpgradeFailure(upd: SystemUpdateStatus, fallbackMsg?: string) {
  resetUpgradeTracking()
  clearTimers()
  status.value = upd
  emit('updated')
  if (upd.error) {
    if (upd.state !== 'failed') {
      restartTimeoutError.value = `升级失败：${upd.error}`
    }
    message.error(`升级失败：${upd.error}`)
  } else if (fallbackMsg) {
    restartTimeoutError.value = fallbackMsg
    message.error(fallbackMsg)
  }
}

async function pollRestartRecovery() {
  if (Date.now() > restartDeadline) {
    restartTimeoutError.value = '等待面板重启超时（已超过 120 秒），请检查服务器容器日志或手动刷新页面。'
    resetUpgradeTracking()
    clearTimers()
    return
  }
  try {
    const info = await systemApi.info()
    if (isVersionUpgraded(info.version)) {
      finishUpgradeSuccess(info.version)
      return
    }
    // 面板已响应但仍是旧版本：检查 /api/system/update 区分“尚未重启完”与“升级失败已回退”
    try {
      const upd = await systemApi.updateStatus()
      if (isVersionUpgraded(upd.current)) {
        status.value = upd
        finishUpgradeSuccess(upd.current)
        return
      }
      status.value = upd
      if (!UPGRADE_ACTIVE_STATES.includes(upd.state)) {
        finishUpgradeFailure(upd, '面板已恢复但仍为旧版本，升级未生效或已回退，请查看服务器日志。')
        return
      }
    } catch {
      // 刚在重启切换瞬间断开，继续等待下一次轮询
    }
  } catch {
    // 面板重启中，忽略短暂网络错误
  }
  restartTimer = window.setTimeout(pollRestartRecovery, 2000)
}

function startRestartWatch() {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
  if (restartTimer !== null) return
  restartTimeoutError.value = ''
  restartDeadline = Date.now() + 120_000
  restartTimer = window.setTimeout(pollRestartRecovery, 2000)
}

function scheduleStatusPoll() {
  if (pollTimer !== null) clearTimeout(pollTimer)
  if (!status.value) return
  if (status.value.state === 'restarting') {
    startRestartWatch()
    return
  }
  if (['checking', 'downloading', 'verifying', 'ready'].includes(status.value.state)) {
    pollTimer = window.setTimeout(async () => {
      await loadStatus(true)
    }, 1500)
  }
}

async function loadStatus(silent = false) {
  if (!silent) loading.value = true
  try {
    const prevState = status.value?.state || ''
    const hadActiveState = UPGRADE_ACTIVE_STATES.includes(prevState)
    const wasUpgrading = hasUpgradeContext() || hadActiveState

    const next = await systemApi.updateStatus()
    status.value = next

    // 若本页发起过升级或之前处于升级中，先检查版本是否已经更新（防止面板快速重启直接跳到 idle 错过 restarting）
    if (wasUpgrading && isVersionUpgraded(next.current)) {
      finishUpgradeSuccess(next.current)
      return
    }

    if (UPGRADE_ACTIVE_STATES.includes(next.state)) {
      previousVersion = previousVersion || next.current || ''
      expectedVersion = expectedVersion || next.latest || ''
      if (next.state === 'restarting') {
        startRestartWatch()
      } else {
        scheduleStatusPoll()
      }
      return
    }

    if (next.state === 'failed' || next.state === 'idle') {
      if (wasUpgrading) {
        if (next.error) {
          finishUpgradeFailure(next)
          return
        }
        if (next.state === 'failed') {
          finishUpgradeFailure(next, '升级失败，请查看服务器日志。')
          return
        }
        if (hadActiveState) {
          finishUpgradeFailure(next, '面板已恢复但仍为旧版本，升级未生效或已回退，请查看服务器日志。')
          return
        }
      }
      resetUpgradeTracking()
      return
    }

    scheduleStatusPoll()
  } catch (err) {
    const lastState = status.value?.state || ''
    if (upgradeTriggered || UPGRADE_ACTIVE_STATES.includes(lastState)) {
      expectedVersion = expectedVersion || status.value?.latest || ''
      previousVersion = previousVersion || status.value?.current || ''
      if (status.value) {
        status.value = { ...status.value, state: 'restarting' }
      }
      startRestartWatch()
      return
    }
    if (!silent) message.error(err instanceof Error ? err.message : '加载系统更新状态失败')
  } finally {
    loading.value = false
  }
}

async function handleCheck() {
  checking.value = true
  restartTimeoutError.value = ''
  try {
    status.value = await systemApi.checkUpdate()
    emit('updated')
    if (status.value.available) {
      message.info(`发现新版本 ${status.value.latest}`)
    } else {
      message.success('当前已是最新版本')
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : '检查更新失败')
  } finally {
    checking.value = false
  }
}

async function handleAutoCheckChange(val: boolean) {
  savingAuto.value = true
  try {
    status.value = await systemApi.saveUpdateSettings(val)
    message.success(val ? '已开启自动检查更新' : '已关闭自动检查更新')
  } catch (err) {
    message.error(err instanceof Error ? err.message : '保存设置失败')
    await loadStatus(true)
  } finally {
    savingAuto.value = false
  }
}

function confirmApply() {
  if (!status.value?.available || !status.value.latest) return
  const targetVer = status.value.latest
  const currentVer = status.value.current
  dialog.warning({
    title: `确认升级面板至 ${targetVer}`,
    content: '升级将从 GitHub 下载经官方签名校验的新版本，升级前自动备份数据库，随后面板将重启约几十秒，所有在线节点会在恢复后自动重连。确认立即升级吗？',
    positiveText: '立即升级',
    negativeText: '取消',
    onPositiveClick: async () => {
      applying.value = true
      restartTimeoutError.value = ''
      try {
        await systemApi.applyUpdate(targetVer)
        previousVersion = currentVer
        expectedVersion = targetVer
        upgradeTriggered = true
        message.info('已开始升级流程')
        await loadStatus(true)
      } catch (err) {
        message.error(err instanceof Error ? err.message : '发起升级失败')
      } finally {
        applying.value = false
      }
    },
  })
}

onMounted(() => {
  loadStatus()
})

onUnmounted(() => {
  clearTimers()
})
</script>

<template>
  <n-card size="small" class="fg-card paired-card" title="系统更新" data-testid="system-update-settings">
    <n-spin :show="loading && !status">
      <div v-if="status" class="update-body">
        <dl class="update-summary">
          <div>
            <dt>当前版本</dt>
            <dd>
              <span class="mono">{{ status.current || '—' }}</span>
              <n-tag v-if="status.available && status.latest" size="tiny" type="warning" :bordered="false" round>可升级</n-tag>
              <n-tag v-else size="tiny" type="success" :bordered="false" round>已是最新</n-tag>
            </dd>
          </div>
          <div>
            <dt>最新版本</dt>
            <dd>
              <span class="mono">{{ status.latest || status.current || '—' }}</span>
              <a
                v-if="status.available && status.release_url"
                :href="status.release_url"
                target="_blank"
                rel="noopener noreferrer"
                class="release-link"
              >
                查看发布页
              </a>
            </dd>
          </div>
          <div><dt>发布时间</dt><dd class="mono">{{ status.published_at ? formatTime(status.published_at) : '—' }}</dd></div>
          <div><dt>上次检查</dt><dd class="mono">{{ status.checked_at ? formatTime(status.checked_at) : '—' }}</dd></div>
        </dl>

        <div v-if="status.available && status.notes" class="notes-box">
          <div class="notes-title">更新日志</div>
          <pre class="notes-content">{{ status.notes }}</pre>
        </div>

        <n-alert
          v-if="isInProgress"
          type="info"
          :bordered="false"
          style="margin-top: 10px"
        >
          <div>{{ stateLabel }}</div>
          <n-progress
            v-if="status.state === 'downloading'"
            type="line"
            :percentage="Math.min(100, Math.max(0, Math.round(status.progress || 0)))"
            :show-indicator="false"
            style="margin-top: 6px"
          />
        </n-alert>

        <n-alert
          v-if="status.state === 'failed' && status.error"
          type="error"
          :bordered="false"
          style="margin-top: 10px"
        >
          升级失败：{{ status.error }}
        </n-alert>

        <n-alert
          v-if="restartTimeoutError"
          type="error"
          :bordered="false"
          style="margin-top: 10px"
        >
          {{ restartTimeoutError }}
        </n-alert>

        <div class="auto-row">
          <div>
            <div class="auto-title">自动检查更新</div>
            <div class="auto-desc">仅检查并提醒新版本，不会自动升级或重启面板。</div>
          </div>
          <n-switch
            :value="status.auto_check"
            :loading="savingAuto"
            @update:value="handleAutoCheckChange"
          />
        </div>
      </div>
      <n-empty v-else-if="!loading" description="暂无更新信息" size="small" />
    </n-spin>

    <div class="card-actions">
      <n-button secondary :loading="checking" :disabled="isInProgress" @click="handleCheck">
        <template #icon><SvgIcon name="refresh" :size="14" /></template>
        检查更新
      </n-button>
      <n-button
        type="primary"
        :loading="applying || isInProgress"
        :disabled="!status?.available || isInProgress"
        @click="confirmApply"
      >
        <template #icon><SvgIcon name="upgrade" :size="14" /></template>
        立即升级
      </n-button>
    </div>
  </n-card>
</template>

<style scoped>
.update-summary {
  margin: 0;
}

.update-summary > div {
  display: grid;
  grid-template-columns: 5.2em minmax(0, 1fr);
  align-items: baseline;
  gap: 8px;
  min-height: 36px;
  padding: 6px 0;
  border-bottom: 1px solid var(--fg-border-subtle);
}

.update-summary dt {
  color: var(--fg-text-2);
  font-size: 13px;
}

.update-summary dd {
  margin: 0;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 13px;
}

.release-link {
  font-size: 12px;
  color: var(--fg-primary);
  text-decoration: none;
}

.release-link:hover {
  text-decoration: underline;
}

.notes-box {
  margin-top: 10px;
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border-subtle);
}

.notes-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--fg-text-2);
  margin-bottom: 6px;
}

.notes-content {
  margin: 0;
  max-height: 140px;
  overflow-y: auto;
  white-space: pre-wrap;
  word-break: break-word;
  font-family: inherit;
  font-size: 12px;
  line-height: 1.55;
  color: var(--fg-text);
}

.auto-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 12px;
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border-subtle);
}

.auto-title {
  font-size: 13px;
  font-weight: 500;
}

.auto-desc {
  font-size: 11.5px;
  color: var(--fg-text-3);
  margin-top: 2px;
}

.card-actions {
  gap: 8px;
}
</style>
