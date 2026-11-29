<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { settingsApi } from '@/api'
import type { PanelSettings, RetentionSettings } from '@/types/api'

const props = defineProps<{ kind: 'panel' | 'retention' }>()
const emit = defineEmits<{ panelSaved: [settings: PanelSettings] }>()
const message = useMessage()
const panel = ref<PanelSettings>()
const retention = ref<Record<keyof RetentionSettings, number | null>>()
const panelError = ref('')
const retentionError = ref('')
const savingPanel = ref(false)
const savingRetention = ref(false)
const fields = [
  { key: 'audit_log_days', label: '审计日志', min: 7, max: 3650 },
  { key: 'conn_log_days', label: '连接日志', min: 1, max: 90 },
  { key: 'traffic_history_days', label: '流量历史', min: 7, max: 3650 },
] as const

async function loadPanel() {
  panelError.value = ''
  try {
    panel.value = await settingsApi.panel()
  } catch (error) {
    panelError.value = error instanceof Error ? error.message : '读取面板设置失败'
  }
}
async function loadRetention() {
  retentionError.value = ''
  try {
    retention.value = await settingsApi.retention()
  } catch (error) {
    retentionError.value = error instanceof Error ? error.message : '读取日志保留设置失败'
  }
}
onMounted(() => {
  if (props.kind === 'panel') void loadPanel()
  else void loadRetention()
})

async function savePanel() {
  if (!panel.value || savingPanel.value) return
  panelError.value = ''
  const url = panel.value.panel_url.trim()
  if (!/^https?:\/\//i.test(url)) {
    panelError.value = '请输入以 http:// 或 https:// 开头的面板地址'
    return
  }
  savingPanel.value = true
  try {
    panel.value = await settingsApi.savePanel({ panel_url: url, trusted_proxies: panel.value.trusted_proxies })
    emit('panelSaved', panel.value)
    message.success('面板设置已保存并生效')
  } catch (error) {
    panelError.value = error instanceof Error ? error.message : '保存面板设置失败'
  } finally {
    savingPanel.value = false
  }
}

async function saveRetention() {
  if (!retention.value || savingRetention.value) return
  retentionError.value = ''
  const body: RetentionSettings = { audit_log_days: 90, conn_log_days: 7, traffic_history_days: 90 }
  for (const field of fields) {
    const n = retention.value[field.key]
    if (n === null || !Number.isInteger(n) || n < field.min || n > field.max) {
      retentionError.value = `${field.label}保留天数须为 ${field.min}–${field.max} 的整数`
      return
    }
    body[field.key] = n
  }
  savingRetention.value = true
  try {
    retention.value = await settingsApi.saveRetention(body)
    message.success('日志保留设置已保存并生效')
  } catch (error) {
    retentionError.value = error instanceof Error ? error.message : '保存日志保留设置失败'
  } finally {
    savingRetention.value = false
  }
}
</script>

<template>
  <n-card v-if="kind === 'panel'" size="small" class="fg-card paired-card runtime-card" title="面板设置" data-testid="panel-settings">
    <p class="hint intro">首次启动时可在 <code>docker-compose.yml</code> 预设，之后以这里的设置为准。</p>
    <n-alert v-if="panelError" type="error" class="form-alert" role="alert">
      {{ panelError }}
      <n-button v-if="!panel" size="tiny" text @click="loadPanel">重试</n-button>
    </n-alert>
    <n-form v-if="panel" class="fill-form" label-placement="top" @submit.prevent="savePanel">
      <label class="setting-field">
        <span>面板地址</span>
        <n-input v-model:value="panel.panel_url" :disabled="savingPanel" aria-label="面板地址" placeholder="https://panel.example.com" />
        <small class="hint">节点要切换到新地址时，请用新安装命令重新安装。原地址可用时仍可一键更新。</small>
      </label>
      <div class="detected" data-testid="detected-proxies">
        <span>已自动识别的代理：</span>
        <ul aria-label="已自动识别的代理">
          <li v-for="address in panel.detected_proxies" :key="address" class="mono">{{ address }}</li>
        </ul>
        <span v-if="panel.cloudflare_proxy" class="cloudflare-detected">Cloudflare（内置网段）</span>
      </div>
      <label class="setting-field">
        <span>额外可信代理（可选）</span>
        <n-input v-model:value="panel.trusted_proxies" :disabled="savingPanel" aria-label="额外可信代理（可选）" placeholder="例如 192.0.2.10,2001:db8::/64" />
        <small class="hint">仅在代理不在本机时填写可信 IP 或网段，多个地址用逗号分隔。填错可能允许伪造来源 IP。</small>
      </label>
      <div class="card-actions">
        <n-button type="primary" attr-type="submit" :loading="savingPanel">保存面板设置</n-button>
      </div>
    </n-form>
    <n-skeleton v-else-if="!panelError" text :repeat="2" />
  </n-card>
  <n-card v-else size="small" class="fg-card paired-card runtime-card" title="日志保留" data-testid="retention-settings">
    <p class="hint intro">首次启动时可在 <code>docker-compose.yml</code> 预设，之后以这里的设置为准。</p>
    <n-alert v-if="retentionError" type="error" class="form-alert" role="alert">
      {{ retentionError }}
      <n-button v-if="!retention" size="tiny" text @click="loadRetention">重试</n-button>
    </n-alert>
    <n-form v-if="retention" class="fill-form" label-placement="top" @submit.prevent="saveRetention">
      <label v-for="field in fields" :key="field.key" class="retention-field">
        <span>{{ field.label }}<small class="hint range">{{ field.min }}–{{ field.max }} 天</small></span>
        <n-input-number v-model:value="retention[field.key]" :disabled="savingRetention" :aria-label="`${field.label}保留天数`" :precision="0">
          <template #suffix>天</template>
        </n-input-number>
      </label>
      <p class="hint cleanup-note">保存后查询立即按新范围显示，超期记录在下次清理时删除。</p>
      <div class="card-actions">
        <n-button type="primary" attr-type="submit" :loading="savingRetention">保存日志保留</n-button>
      </div>
    </n-form>
    <n-skeleton v-else-if="!retentionError" text :repeat="2" />
  </n-card>
</template>

<style scoped>
.runtime-card { min-width: 0; }
.hint { color: var(--fg-text-2); font-size: 12.5px; line-height: 1.55; overflow-wrap: anywhere; }
.intro { margin: 0 0 14px; }
.form-alert { margin-bottom: 14px; overflow-wrap: anywhere; }
.setting-field { display: grid; grid-template-columns: minmax(0, 1fr); gap: 5px; margin-bottom: 14px; }
.retention-field { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 135px); align-items: center; gap: 12px; margin-bottom: 10px; }
.range { display: block; }
.detected { margin-bottom: 14px; font-size: 12.5px; color: var(--fg-text-2); }
.detected ul { display: flex; flex-wrap: wrap; gap: 5px 7px; list-style: none; padding: 0; margin: 5px 0 0; }
.cloudflare-detected { display: block; margin-top: 5px; }
.detected li { background: var(--fg-surface-2); border-radius: 5px; padding: 2px 6px; overflow-wrap: anywhere; min-width: 0; }
.cleanup-note { margin: 10px 0 0; }
</style>
