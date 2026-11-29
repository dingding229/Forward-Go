<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useDialog, useMessage, type FormInst, type FormRules } from 'naive-ui'
import { authApi, backupApi, systemApi } from '@/api'
import { useAuthStore } from '@/stores/auth'
import { copyText } from '@/utils/format'
import type { SystemInfo } from '@/types/api'
import SvgIcon from '@/components/SvgIcon.vue'
import AutoBackupCard from '@/components/AutoBackupCard.vue'
import RuntimeSettingsCard from '@/components/RuntimeSettingsCard.vue'
import SystemUpdateCard from '@/components/SystemUpdateCard.vue'
import IpDataCard from '@/components/IpDataCard.vue'

const router = useRouter()
const message = useMessage()
const dialog = useDialog()
const authStore = useAuthStore()

const sysInfo = ref<SystemInfo | null>(null)
const sysLoading = ref(false)

// Change password
const formRef = ref<FormInst | null>(null)
const submitting = ref(false)
const form = reactive({
  old_password: '',
  new_password: '',
  confirm_password: '',
})

const rules: FormRules = {
  old_password: [{ required: true, message: '请输入当前密码', trigger: 'blur' }],
  new_password: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    { min: 8, message: '新密码至少 8 位', trigger: 'blur' },
  ],
  confirm_password: [
    { required: true, message: '请再次输入新密码', trigger: 'blur' },
    {
      validator: (_rule, val: string) => {
        if (val !== form.new_password) return new Error('两次输入的新密码不一致')
        return true
      },
      trigger: ['blur', 'input'],
    },
  ],
}

// Backup export
const exportPassword = ref('')
const includeTraffic = ref(true)
const exporting = ref(false)

// Backup import
const importFile = ref<File | null>(null)
const importPassword = ref('')
const importing = ref(false)
const fileInputRef = ref<HTMLInputElement | null>(null)

async function loadSystemInfo() {
  sysLoading.value = true
  try {
    sysInfo.value = await systemApi.info()
  } catch (err) {
    message.error(err instanceof Error ? err.message : '加载系统信息失败')
  } finally {
    sysLoading.value = false
  }
}

onMounted(() => {
  loadSystemInfo()
})

async function handleChangePassword() {
  try {
    await formRef.value?.validate()
  } catch {
    return
  }

  submitting.value = true
  try {
    await authApi.changePassword({
      old_password: form.old_password,
      new_password: form.new_password,
    })
    message.success('密码修改成功，请使用新密码重新登录')
    authStore.logout()
    router.replace('/login')
  } catch (err) {
    message.error(err instanceof Error ? err.message : '修改密码失败')
  } finally {
    submitting.value = false
  }
}

async function handleCopyUrl() {
  if (!sysInfo.value?.panel_url) return
  const ok = await copyText(sysInfo.value.panel_url)
  if (ok) message.success('已复制面板地址')
  else message.error('复制失败')
}

const PANEL_UPGRADE_CMD = 'docker compose pull && docker compose up -d'

async function handleCopyUpgradeCmd() {
  const ok = await copyText(PANEL_UPGRADE_CMD)
  if (ok) message.success('已复制升级命令')
  else message.error('复制失败')
}

async function handleExport() {
  if (!exportPassword.value) {
    message.warning('请输入当前管理员密码以验证身份')
    return
  }
  exporting.value = true
  try {
    const { blob, filename } = await backupApi.exportBackup(exportPassword.value, includeTraffic.value)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    const stamp = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14)
    a.download = filename || `forward-go-backup-${stamp}.json`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(url)
    exportPassword.value = ''
    message.success('备份已导出')
  } catch (err) {
    message.error(err instanceof Error ? err.message : '导出备份失败')
  } finally {
    exporting.value = false
  }
}

function handleFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  const f = input.files?.[0] || null
  if (f && f.size > 50 * 1024 * 1024) {
    message.error('备份文件大小不能超过 50 MiB')
    input.value = ''
    importFile.value = null
    return
  }
  importFile.value = f
}

function confirmImport() {
  if (!importFile.value) {
    message.warning('请先选择要导入的备份文件')
    return
  }
  if (!importPassword.value) {
    message.warning('请输入当前管理员密码以确认导入')
    return
  }
  const file = importFile.value
  const pwd = importPassword.value
  dialog.error({
    title: '确认覆盖导入备份',
    content: `即将使用「${file.name}」覆盖现有节点、规则和流量记录；原有节点连接会断开。确认继续吗？`,
    positiveText: '确认覆盖导入',
    negativeText: '取消',
    onPositiveClick: async () => {
      importing.value = true
      try {
        const res = await backupApi.importBackup(file, pwd)
        message.success(`导入成功：已恢复 ${res.nodes} 个节点、${res.rules} 条规则`)
        importFile.value = null
        importPassword.value = ''
        if (fileInputRef.value) fileInputRef.value.value = ''
      } catch (err) {
        message.error(err instanceof Error ? err.message : '导入失败')
      } finally {
        importing.value = false
      }
    },
  })
}
</script>

<template>
  <div class="page-header">
    <div>
      <h2 class="page-title">系统设置</h2>
      <div class="page-sub">面板地址、访问安全与备份恢复</div>
    </div>
  </div>

  <div class="settings-grid">
    <n-card size="small" class="fg-card paired-card" title="系统信息" data-testid="system-info-settings">
      <n-spin :show="sysLoading">
        <n-alert v-if="sysInfo?.update_available && sysInfo?.latest_version" type="info" :bordered="false" class="version-alert">
          <div class="version-title">
            发现新版本 <span class="mono">{{ sysInfo.latest_version }}</span>（当前 {{ sysInfo.version }}）
          </div>
          <div class="upgrade-command">
            <code class="mono">{{ PANEL_UPGRADE_CMD }}</code>
            <n-button size="tiny" type="primary" secondary @click="handleCopyUpgradeCmd">
              <template #icon><SvgIcon name="copy" :size="12" /></template>
              复制升级命令
            </n-button>
          </div>
        </n-alert>
        <dl v-if="sysInfo" class="system-summary">
          <div>
            <dt>面板版本</dt>
            <dd>
              <span class="mono">{{ sysInfo.version }}</span>
              <n-tag v-if="sysInfo.update_available && sysInfo.latest_version" size="tiny" type="warning" :bordered="false" round>
                最新 {{ sysInfo.latest_version }}
              </n-tag>
              <n-tag v-else-if="sysInfo.latest_version" size="tiny" type="success" :bordered="false" round>已是最新</n-tag>
            </dd>
          </div>
          <div><dt>内置被控</dt><dd class="mono">{{ sysInfo.agent_version || '—' }}</dd></div>
          <div><dt>转发内核</dt><dd class="mono">{{ sysInfo.core_version || '—' }}</dd></div>
          <div><dt>面板地址</dt><dd class="mono">{{ sysInfo.panel_url }}</dd></div>
        </dl>
        <n-empty v-else-if="!sysLoading" description="暂无系统信息" size="small" />
      </n-spin>
      <div v-if="sysInfo" class="card-actions">
        <n-button secondary type="primary" @click="handleCopyUrl">
          <template #icon><SvgIcon name="copy" :size="14" /></template>
          复制面板地址
        </n-button>
      </div>
    </n-card>

    <n-card size="small" class="fg-card paired-card" title="修改管理员密码" data-testid="password-settings">
      <p class="card-tip">修改后，所有已登录的设备都需重新登录。</p>
      <n-form ref="formRef" class="fill-form" :model="form" :rules="rules" label-placement="top" @submit.prevent="handleChangePassword">
        <n-form-item label="当前密码" path="old_password">
          <n-input v-model:value="form.old_password" type="password" show-password-on="click" placeholder="请输入当前密码" autocomplete="current-password" />
        </n-form-item>
        <div class="password-fields">
          <n-form-item label="新密码（至少 8 位）" path="new_password">
            <n-input v-model:value="form.new_password" type="password" show-password-on="click" placeholder="请输入新密码" autocomplete="new-password" />
          </n-form-item>
          <n-form-item label="确认新密码" path="confirm_password">
            <n-input v-model:value="form.confirm_password" type="password" show-password-on="click" placeholder="请再次输入新密码" autocomplete="new-password" />
          </n-form-item>
        </div>
        <div class="card-actions">
          <n-button type="primary" attr-type="submit" :loading="submitting">更新密码</n-button>
        </div>
      </n-form>
    </n-card>

    <SystemUpdateCard @updated="loadSystemInfo" />
    <IpDataCard />

    <RuntimeSettingsCard kind="panel" @panel-saved="loadSystemInfo" />
    <RuntimeSettingsCard kind="retention" />

    <div class="settings-span"><AutoBackupCard /></div>

    <n-card size="small" class="fg-card paired-card" title="导出配置备份" data-testid="export-settings">
      <p class="card-tip">备份包含节点令牌，请妥善保管；不含管理员账号和登录凭证。</p>
      <form class="fill-form" @submit.prevent="handleExport">
        <label class="field-block">
          <span class="field-label">管理员密码</span>
          <n-input v-model:value="exportPassword" type="password" show-password-on="click" placeholder="请输入当前管理员密码" autocomplete="current-password" />
        </label>
        <n-checkbox v-model:checked="includeTraffic">包含历史小时流量</n-checkbox>
        <div class="card-actions">
          <n-button type="primary" attr-type="submit" :loading="exporting">
            <template #icon><SvgIcon name="download" :size="14" /></template>
            导出备份
          </n-button>
        </div>
      </form>
    </n-card>

    <n-card size="small" class="fg-card paired-card" title="导入恢复备份" data-testid="import-settings">
      <p class="card-tip">导入会覆盖现有节点、规则和流量记录。</p>
      <form class="fill-form" @submit.prevent="confirmImport">
        <label class="field-block">
          <span class="field-label">管理员密码</span>
          <n-input v-model:value="importPassword" type="password" show-password-on="click" placeholder="请输入当前管理员密码" autocomplete="current-password" />
        </label>
        <input ref="fileInputRef" type="file" accept=".json,application/json" hidden @change="handleFileChange" />
        <button type="button" class="dropzone" @click="fileInputRef?.click()">
          <template v-if="importFile">
            <span>{{ importFile.name }}</span>
            <small>重新选择（{{ (importFile.size / 1024).toFixed(1) }} KB）</small>
          </template>
          <template v-else>选择备份文件（上限 50 MB）</template>
        </button>
        <div class="card-actions">
          <n-button type="error" secondary attr-type="submit" :loading="importing">
            <template #icon><SvgIcon name="upload" :size="14" /></template>
            校验并覆盖导入
          </n-button>
        </div>
      </form>
    </n-card>
  </div>
</template>

<style scoped>
.settings-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: 16px; align-items: stretch; }
.settings-grid > * { min-width: 0; }
.settings-grid :deep(.paired-card > .n-card-content), .settings-grid :deep(.fill-form) {
  display: flex; flex: 1 1 auto; flex-direction: column; min-width: 0;
}
.settings-grid :deep(.card-actions) { margin-top: auto; padding-top: 12px; display: flex; flex-wrap: wrap; }
.card-tip { font-size: 12.5px; color: var(--fg-text-2); margin: 0 0 12px; }
.field-block { display: block; margin-bottom: 12px; }
.field-label { display: block; font-size: 12.5px; font-weight: 500; color: var(--fg-text-2); margin-bottom: 6px; }
.password-fields { display: grid; grid-template-columns: minmax(0, 1fr); gap: 0 12px; }
.system-summary { margin: 0; }
.system-summary > div {
  display: grid; grid-template-columns: 5.2em minmax(0, 1fr); align-items: baseline;
  gap: 8px; min-height: 39px; padding: 8px 0; border-bottom: 1px solid var(--fg-border);
}
.system-summary dt { color: var(--fg-text-2); }
.system-summary dd { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; margin: 0; overflow-wrap: anywhere; }
.system-summary dd > span { min-width: 0; }
.version-alert { margin-bottom: 10px; }
.version-title { font-weight: 600; margin-bottom: 6px; }
.upgrade-command { display: flex; gap: 6px 8px; flex-wrap: wrap; align-items: center; }
.upgrade-command code { font-size: 12px; overflow-wrap: anywhere; }
.dropzone {
  width: 100%; border: 1px dashed var(--fg-border); border-radius: 8px;
  padding: 8px 10px; text-align: center; background: var(--fg-surface-2);
  color: var(--fg-text-2); font-size: 12.5px; cursor: pointer; overflow-wrap: anywhere;
}
.dropzone small { display: block; }
.dropzone:hover, .dropzone:focus-visible { border-color: var(--fg-primary); }
@media (min-width: 900px) {
  .settings-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .settings-span { grid-column: 1 / -1; }
  .password-fields { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
