<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useDialog, useMessage } from 'naive-ui'
import { backupApi } from '@/api'
import type { AutoBackupConfig, AutoBackupFile, AutoBackupStatus } from '@/types/api'
import { formatBytes, formatTime } from '@/utils/format'

const message = useMessage()
const dialog = useDialog()
const status = ref<AutoBackupStatus | null>(null)
const failure = ref('')
const saving = ref(false)
const starting = ref(false)
const waitingForRun = ref(false)
const downloadOpen = ref(false)
const downloadFile = ref<AutoBackupFile | null>(null)
const password = ref('')
const downloading = ref(false)
const downloadError = ref('')
const form = reactive<Omit<AutoBackupConfig, 'retention'> & { retention: number | null }>({
  enabled: true, frequency: 'daily', daily_time: '03:00', interval_hours: 24, retention: 7, include_traffic: true,
})
const frequencies = [{ label: '每天', value: 'daily' }, { label: '按小时间隔', value: 'interval' }]
const hours = [6, 12, 24].map((value) => ({ label: `每 ${value} 小时`, value }))
let timer: ReturnType<typeof setTimeout> | undefined
let controller: AbortController | undefined
let alive = true

function refreshSoon() {
  clearTimeout(timer)
  if (alive) timer = setTimeout(() => void refresh(), status.value?.running || waitingForRun.value ? 1000 : 15000)
}

async function refresh() {
  controller?.abort()
  const request = new AbortController()
  controller = request
  try {
    const next = await backupApi.autoStatus(request.signal)
    if (!alive || request.signal.aborted) return
    if (!status.value) Object.assign(form, next.config)
    status.value = next
    failure.value = ''
    if (!next.running && waitingForRun.value) {
      waitingForRun.value = false
      if (next.last_result === 'success') message.success('备份已完成')
      else if (next.last_result === 'error') message.error(next.last_error || '备份失败')
    }
  } catch (error) {
    if (alive && !request.signal.aborted) failure.value = error instanceof Error ? error.message : '读取自动备份状态失败'
  } finally {
    if (controller === request) refreshSoon()
  }
}

onMounted(() => void refresh())
onBeforeUnmount(() => {
  alive = false
  clearTimeout(timer)
  controller?.abort()
  password.value = ''
})

function when(ts: number) {
  if (!ts) return '尚未运行'
  try {
    if (status.value?.timezone) {
      return new Intl.DateTimeFormat('zh-CN', {
        timeZone: status.value.timezone, year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
      }).format(new Date(ts * 1000))
    }
  } catch { /* Fall back to browser time if the system zone has no Intl name. */ }
  return formatTime(ts)
}

async function save() {
  const retention = form.retention
  if (retention === null || !Number.isInteger(retention) || retention < 1 || retention > 30) {
    message.warning('保留份数必须为 1 至 30 的整数')
    return
  }
  if (!/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(form.daily_time)) {
    message.warning('执行时间需使用 24 小时制，例如 03:00')
    return
  }
  saving.value = true
  try {
    const stored = await backupApi.saveAuto({ ...form, retention })
    Object.assign(form, stored)
    message.success('自动备份设置已保存')
    await refresh()
  } catch (error) {
    message.error(error instanceof Error ? error.message : '保存自动备份设置失败')
  } finally {
    saving.value = false
  }
}

async function runNow() {
  starting.value = true
  try {
    await backupApi.runAuto()
    waitingForRun.value = true
    await refresh()
  } catch (error) {
    message.error(error instanceof Error ? error.message : '无法启动备份')
    await refresh()
  } finally {
    starting.value = false
  }
}

function openDownload(file: AutoBackupFile) {
  password.value = ''
  downloadError.value = ''
  downloadFile.value = file
  downloadOpen.value = true
}

function closeDownload(show: boolean) {
  if (!show && !downloading.value) {
    downloadOpen.value = false
    password.value = ''
    downloadError.value = ''
    downloadFile.value = null
  }
}

async function download() {
  const file = downloadFile.value
  if (!file || downloading.value) return
  if (!password.value) {
    downloadError.value = '请输入当前管理员密码'
    return
  }
  downloading.value = true
  downloadError.value = ''
  try {
    const { blob, filename } = await backupApi.downloadAuto(file.name, password.value)
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename || file.name.replace(/\.gz$/, '')
    document.body.appendChild(link)
    link.click()
    link.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    downloading.value = false
    closeDownload(false)
    message.success('已下载可直接导入的备份 JSON')
  } catch (error) {
    downloadError.value = error instanceof Error ? error.message : '下载失败'
    password.value = ''
  } finally {
    downloading.value = false
  }
}

function confirmDelete(file: AutoBackupFile) {
  dialog.warning({
    title: '删除这份备份？',
    content: `将永久删除「${file.name}」。此操作不会更改当前节点或规则。`,
    positiveText: '删除备份', negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await backupApi.deleteAuto(file.name)
        message.success('备份已删除')
        await refresh()
      } catch (error) {
        message.error(error instanceof Error ? error.message : '删除失败')
      }
    },
  })
}
</script>

<template>
  <n-card size="small" title="自动备份" class="fg-card auto-backup" data-testid="auto-backup">
    <p class="hint intro">定期备份节点、规则和所选流量记录。备份包含节点令牌，请妥善保管并另做异地备份。首次启动时可在 <code>docker-compose.yml</code> 预设，之后以这里的设置为准。</p>
    <n-alert v-if="failure" type="error" :show-icon="false" title="无法读取备份状态">{{ failure }}</n-alert>
    <n-form v-if="status" label-placement="top" :show-feedback="false" @submit.prevent="save">
      <div class="toggle-grid" data-testid="backup-toggles">
        <n-form-item label="启用自动备份"><n-switch v-model:value="form.enabled" aria-label="启用自动备份" /></n-form-item>
        <n-form-item label="包含流量数据"><n-switch v-model:value="form.include_traffic" aria-label="包含流量数据" /></n-form-item>
      </div>
      <div class="schedule-grid" data-testid="backup-schedule">
        <n-form-item label="执行频率">
          <n-select v-model:value="form.frequency" :options="frequencies" :disabled="!form.enabled" aria-label="执行频率" />
        </n-form-item>
        <n-form-item v-if="form.frequency === 'daily'" label="每日执行时间">
          <n-input v-model:value="form.daily_time" :disabled="!form.enabled" placeholder="03:00" :maxlength="5" aria-label="每日执行时间" />
        </n-form-item>
        <n-form-item v-else label="备份间隔">
          <n-select v-model:value="form.interval_hours" :options="hours" :disabled="!form.enabled" aria-label="备份间隔" />
        </n-form-item>
        <n-form-item label="保留份数">
          <n-input-number v-model:value="form.retention" :disabled="!form.enabled" :min="1" :max="30" :precision="0" aria-label="保留份数" />
        </n-form-item>
      </div>
      <div class="form-footer">
        <span class="hint">面板时区：{{ status.timezone }}</span>
        <div class="form-actions">
          <n-button secondary type="primary" attr-type="button" :loading="starting || waitingForRun || status.running"
            :disabled="starting || waitingForRun || status.running" @click="runNow">立即备份</n-button>
          <n-button type="primary" attr-type="submit" :loading="saving">保存设置</n-button>
        </div>
      </div>
    </n-form>
    <n-skeleton v-else-if="!failure" text :repeat="2" />

    <section v-if="status" class="history">
      <div class="history-title">
        <h3>最近一次运行</h3>
      </div>
      <div class="run-state" aria-live="polite">
        <n-tag v-if="status.running || waitingForRun" size="small" type="info">正在备份</n-tag>
        <n-tag v-else-if="status.last_result === 'success'" size="small" type="success">成功</n-tag>
        <n-tag v-else-if="status.last_result === 'error'" size="small" type="error">失败</n-tag>
        <n-tag v-else size="small">尚未运行</n-tag>
        <span v-if="status.last_run" class="hint">{{ when(status.last_run) }}</span>
      </div>
      <n-alert v-if="status.last_error" type="error" :show-icon="false" class="result-error">{{ status.last_error }}</n-alert>
      <n-alert v-if="status.storage_error" type="warning" :show-icon="false" class="result-error">{{ status.storage_error }}</n-alert>
    </section>

    <section v-if="status" class="history">
      <div class="history-title">
        <h3>备份文件</h3>
        <span class="hint">{{ status.files.length }} 份</span>
      </div>
      <div v-if="status.files.length" class="files">
        <div class="file-head" aria-hidden="true"><span>文件名</span><span>创建时间</span><span>大小</span><span>操作</span></div>
        <ul class="file-list">
          <li v-for="file in status.files" :key="file.name" class="file-row" data-testid="auto-backup-file">
            <span class="file-name mono">{{ file.name }}</span>
            <span class="file-meta"><span class="mobile-label">创建时间</span>{{ when(file.created_at) }}</span>
            <span class="file-meta"><span class="mobile-label">大小</span>{{ formatBytes(file.size) }}</span>
            <div class="file-actions">
              <n-button text type="primary" @click="openDownload(file)">下载</n-button>
              <n-button text type="error" @click="confirmDelete(file)">删除</n-button>
            </div>
          </li>
        </ul>
      </div>
      <n-empty v-else size="small" description="还没有备份文件" class="files-empty" />
    </section>
  </n-card>

  <n-modal :show="downloadOpen" preset="card" title="下载备份" style="width: min(440px, calc(100vw - 32px))"
    :mask-closable="!downloading" :close-on-esc="!downloading" :closable="!downloading" @update:show="closeDownload">
    <p v-if="downloadFile" class="file-name mono download-filename">{{ downloadFile.name }}</p>
    <p class="hint">备份含有节点令牌，下载前请验证管理员密码。</p>
    <n-form label-placement="top" @submit.prevent="download">
      <n-form-item label="管理员密码" :feedback="downloadError || undefined" :validation-status="downloadError ? 'error' : undefined">
        <n-input v-model:value="password" type="password" placeholder="请输入当前管理员密码" autocomplete="current-password" />
      </n-form-item>
      <div class="dialog-actions">
        <n-button :disabled="downloading" @click="closeDownload(false)">取消</n-button>
        <n-button type="primary" attr-type="submit" :loading="downloading">验证并下载</n-button>
      </div>
    </n-form>
  </n-modal>
</template>

<style scoped>
.auto-backup, .toggle-grid > *, .schedule-grid > *, .file-row > * { min-width: 0; }
.hint, .file-meta { color: var(--fg-text-2); font-size: 12.5px; }
.intro { margin: 0 0 14px; }
.toggle-grid, .schedule-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px 16px; }
.schedule-grid :deep(.n-input-number) { width: 100%; }
.form-footer, .form-actions, .history-title, .run-state { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.form-footer { justify-content: space-between; margin-top: 14px; }
.form-actions { justify-content: flex-end; margin-left: auto; }
.history { border-top: 1px solid var(--fg-border); margin-top: 18px; padding-top: 16px; }
.history-title { justify-content: space-between; margin-bottom: 10px; }
.history-title h3 { font-size: 14px; margin: 0; }
.result-error { margin-top: 10px; overflow-wrap: anywhere; }
.file-head { display: none; }
.file-list { margin: 0; padding: 0; list-style: none; }
.file-row {
  display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 8px 14px; align-items: center;
  padding: 12px; border: 1px solid var(--fg-border); border-radius: 8px; margin-top: 8px;
}
.file-name { grid-column: 1 / -1; overflow-wrap: anywhere; font-size: 13px; }
.mobile-label { display: block; color: var(--fg-text-3); }
.file-actions { grid-column: 1 / -1; display: flex; justify-content: flex-end; gap: 14px; }
.files-empty { padding: 14px; }
.download-filename { margin: 0 0 8px; color: var(--fg-text-2); }
.dialog-actions { display: flex; flex-wrap: wrap; gap: 10px; justify-content: flex-end; }
@media (min-width: 768px) {
  .toggle-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .schedule-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .file-head, .file-row {
    display: grid; grid-template-columns: minmax(0, 1fr) minmax(126px, .52fr) minmax(55px, .22fr) minmax(86px, .22fr);
    align-items: center; gap: 14px; padding: 10px 12px;
  }
  .file-head { background: var(--fg-surface-2); border-radius: 6px; font-size: 12px; color: var(--fg-text-3); }
  .file-row { border: 0; border-bottom: 1px solid var(--fg-border); border-radius: 0; margin-top: 0; }
  .file-name, .file-actions { grid-column: auto; }
  .file-actions { justify-content: flex-start; }
  .mobile-label { display: none; }
}
</style>
