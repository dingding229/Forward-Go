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
    message.warning('请先选择要导入的备份 JSON 文件')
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
    content: `即将使用「${file.name}」整体事务替换现有节点、规则与流量数据，现有数据将被覆盖且旧 Token 连接会立即断开。确认继续吗？`,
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
      <div class="page-sub">管理员安全、配置备份恢复与运行时版本信息</div>
    </div>
  </div>

  <n-grid cols="1 m:2" responsive="screen" :x-gap="16" :y-gap="16">
    <n-gi>
      <n-card size="small" class="fg-card" title="修改管理员密码">
        <div class="card-tip">修改成功后所有已签发的 JWT 会话将立即失效，需重新登录。</div>
        <n-form ref="formRef" :model="form" :rules="rules" label-placement="top" @submit.prevent="handleChangePassword">
          <n-form-item label="当前密码" path="old_password">
            <n-input
              v-model:value="form.old_password"
              type="password"
              show-password-on="click"
              placeholder="请输入当前密码"
              autocomplete="current-password"
            />
          </n-form-item>
          <n-form-item label="新密码（≥ 8 位）" path="new_password">
            <n-input
              v-model:value="form.new_password"
              type="password"
              show-password-on="click"
              placeholder="至少 8 位"
              autocomplete="new-password"
            />
          </n-form-item>
          <n-form-item label="确认新密码" path="confirm_password">
            <n-input
              v-model:value="form.confirm_password"
              type="password"
              show-password-on="click"
              placeholder="请再次输入新密码"
              autocomplete="new-password"
            />
          </n-form-item>
          <n-button type="primary" attr-type="submit" :loading="submitting">更新密码</n-button>
        </n-form>
      </n-card>
    </n-gi>

    <n-gi>
      <n-card size="small" class="fg-card" title="系统信息">
        <div class="card-tip">当前面板程序及内置被控二进制版本。</div>
        <n-spin :show="sysLoading">
          <n-alert
            v-if="sysInfo?.update_available && sysInfo?.latest_version"
            type="info"
            :bordered="false"
            style="margin-bottom: 12px"
          >
            <div style="font-weight: 600; margin-bottom: 6px">
              发现面板新版本 <span class="mono">{{ sysInfo.latest_version }}</span>（当前 {{ sysInfo.version }}）
            </div>
            <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
              <code class="mono" style="font-size: 12px">{{ PANEL_UPGRADE_CMD }}</code>
              <n-button size="tiny" type="primary" secondary @click="handleCopyUpgradeCmd">
                <template #icon><SvgIcon name="copy" :size="12" /></template>
                复制升级命令
              </n-button>
            </div>
          </n-alert>

          <n-descriptions v-if="sysInfo" label-placement="left" :column="1" bordered size="small">
            <n-descriptions-item label="面板版本 (Forward-Go)">
              <n-space align="center" :size="6">
                <span class="mono">{{ sysInfo.version }}</span>
                <n-tag v-if="sysInfo.update_available && sysInfo.latest_version" size="tiny" type="warning" :bordered="false" round>
                  最新 {{ sysInfo.latest_version }}
                </n-tag>
                <n-tag v-else-if="sysInfo.latest_version" size="tiny" type="success" :bordered="false" round>
                  已是最新
                </n-tag>
              </n-space>
            </n-descriptions-item>
            <n-descriptions-item label="内置被控 (fwd-agent)">
              <span class="mono">{{ sysInfo.agent_version || '-' }}</span>
            </n-descriptions-item>
            <n-descriptions-item label="转发内核 (fwd-core)">
              <span class="mono">{{ sysInfo.core_version || '-' }}</span>
            </n-descriptions-item>
            <n-descriptions-item label="面板地址 (PANEL_URL)">
              <n-space align="center" :size="6">
                <span class="mono" style="word-break: break-all">{{ sysInfo.panel_url }}</span>
                <n-button size="tiny" quaternary type="primary" @click="handleCopyUrl">
                  <template #icon><SvgIcon name="copy" :size="13" /></template>
                  复制
                </n-button>
              </n-space>
            </n-descriptions-item>
          </n-descriptions>
          <n-empty v-else-if="!sysLoading" description="暂无系统信息" size="small" />
        </n-spin>
      </n-card>
    </n-gi>

    <n-gi>
      <n-card size="small" class="fg-card" title="导出配置备份">
        <div class="card-tip">备份包含节点 Token（不含管理员密码和 JWT 密钥），导出前需验证密码。</div>
        <div class="field-block">
          <label class="field-label">管理员密码确认</label>
          <n-input
            v-model:value="exportPassword"
            type="password"
            show-password-on="click"
            placeholder="请输入当前管理员密码"
          />
        </div>
        <div style="margin-bottom: 14px">
          <n-checkbox v-model:checked="includeTraffic">
            包含历史小时级流量数据（traffic_hourly）
          </n-checkbox>
        </div>
        <n-button type="primary" :loading="exporting" @click="handleExport">
          <template #icon><SvgIcon name="download" :size="14" /></template>
          导出 JSON 备份
        </n-button>
      </n-card>
    </n-gi>

    <n-gi>
      <n-card size="small" class="fg-card" title="导入恢复备份">
        <div class="card-tip">校验通过后将整体事务替换现有节点、规则与流量，请谨慎操作。</div>
        <div class="dropzone" @click="fileInputRef?.click()">
          <input
            ref="fileInputRef"
            type="file"
            accept=".json,application/json"
            style="display: none"
            @change="handleFileChange"
          />
          <template v-if="importFile">
            <strong class="mono">{{ importFile.name }}</strong>
            <div style="font-size: 12px; color: var(--fg-text-3); margin-top: 2px">
              点击重新选择（{{ (importFile.size / 1024).toFixed(1) }} KB）
            </div>
          </template>
          <template v-else>
            点击选择 <code>forward-go-backup-*.json</code> 文件（上限 50MB）
          </template>
        </div>
        <div class="field-block">
          <label class="field-label">管理员密码确认</label>
          <n-input
            v-model:value="importPassword"
            type="password"
            show-password-on="click"
            placeholder="请输入当前管理员密码"
          />
        </div>
        <n-button type="error" secondary :loading="importing" @click="confirmImport">
          <template #icon><SvgIcon name="upload" :size="14" /></template>
          校验并覆盖导入
        </n-button>
      </n-card>
    </n-gi>
    <n-gi><RuntimeSettingsCard kind="panel" @panel-saved="loadSystemInfo" /></n-gi>
    <n-gi><RuntimeSettingsCard kind="retention" /></n-gi>
    <n-gi span="1 m:2">
      <AutoBackupCard />
    </n-gi>
  </n-grid>
</template>

<style scoped>
.card-tip {
  font-size: 12.5px;
  color: var(--fg-text-2);
  margin-bottom: 14px;
}

.field-block {
  margin-bottom: 12px;
}

.field-label {
  display: block;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--fg-text-2);
  margin-bottom: 6px;
}

.dropzone {
  border: 1.5px dashed var(--fg-border);
  border-radius: 10px;
  padding: 16px;
  text-align: center;
  background: var(--fg-surface-2);
  color: var(--fg-text-2);
  font-size: 12.5px;
  margin-bottom: 12px;
  cursor: pointer;
  transition: border-color 0.15s;
}

.dropzone:hover {
  border-color: var(--fg-primary);
}
</style>
