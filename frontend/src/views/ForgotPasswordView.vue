<script setup lang="ts">
import { computed, onUnmounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useMessage, type FormInst, type FormRules } from 'naive-ui'
import { authApi } from '@/api'
import { useThemeStore } from '@/stores/theme'
import SvgIcon from '@/components/SvgIcon.vue'

const router = useRouter()
const message = useMessage()
const themeStore = useThemeStore()

const formRef = ref<FormInst | null>(null)
const requestingCode = ref(false)
const submitting = ref(false)
const cooldown = ref(0)
const errorText = ref('')
const codeSent = ref(false)

let cooldownTimer: number | null = null

const form = reactive({
  code: '',
  new_password: '',
  confirm_password: '',
})

const rules: FormRules = {
  code: [{ required: true, message: '请输入日志中打印的 8 位重置码', trigger: 'blur' }],
  new_password: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    { min: 8, message: '新密码长度至少 8 位', trigger: 'blur' },
  ],
  confirm_password: [
    { required: true, message: '请再次输入新密码', trigger: 'blur' },
    {
      validator: (_rule, val: string) => {
        if (val !== form.new_password) return new Error('两次输入的密码不一致')
        return true
      },
      trigger: ['blur', 'input'],
    },
  ],
}

const nextThemeIcon = computed(() => (themeStore.isDark ? 'sun' : 'moon'))

function toggleTheme() {
  themeStore.setMode(themeStore.isDark ? 'light' : 'dark')
}

onUnmounted(() => {
  if (cooldownTimer !== null) clearInterval(cooldownTimer)
})

async function handleRequestCode() {
  errorText.value = ''
  requestingCode.value = true
  try {
    await authApi.forgot()
    codeSent.value = true
    message.success('请求已受理，请查看面板容器日志')
    cooldown.value = 60
    if (cooldownTimer !== null) clearInterval(cooldownTimer)
    cooldownTimer = window.setInterval(() => {
      cooldown.value--
      if (cooldown.value <= 0 && cooldownTimer !== null) {
        clearInterval(cooldownTimer)
        cooldownTimer = null
      }
    }, 1000)
  } catch (err) {
    errorText.value = err instanceof Error ? err.message : '生成重置码失败'
  } finally {
    requestingCode.value = false
  }
}

async function handleSubmit() {
  errorText.value = ''
  try {
    await formRef.value?.validate()
  } catch {
    return
  }

  submitting.value = true
  try {
    await authApi.reset({
      code: form.code.trim(),
      new_password: form.new_password,
    })
    message.success('密码重置成功，请使用新密码登录')
    router.replace('/login')
  } catch (err) {
    errorText.value = err instanceof Error ? err.message : '重置密码失败'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="auth-page">
    <div class="theme-btn">
      <n-button quaternary circle title="切换亮/暗主题" @click="toggleTheme">
        <template #icon><SvgIcon :name="nextThemeIcon" :size="18" /></template>
      </n-button>
    </div>

    <n-card class="auth-card fg-card" :bordered="true" size="large">
      <div class="auth-header">
        <div class="auth-logo">FG</div>
        <div>
          <h1 class="auth-title">重置管理员密码</h1>
          <div class="auth-sub">通过服务器日志中的一次性重置码找回</div>
        </div>
      </div>

      <n-alert type="warning" :bordered="false" style="margin-bottom: 14px">
        重置成功后，所有历史登录会话（JWT）将立即失效，需重新登录。
      </n-alert>

      <n-alert v-if="codeSent" type="info" :bordered="false" style="margin-bottom: 14px">
        请查看面板容器日志。60 秒内不会重复生成重置码；生成的码 15 分钟内有效，仅可用一次。
      </n-alert>

      <n-alert v-if="errorText" type="error" :bordered="false" style="margin-bottom: 14px">
        {{ errorText }}
      </n-alert>

      <n-form ref="formRef" :model="form" :rules="rules" label-placement="top" @submit.prevent="handleSubmit">
        <n-form-item label="日志重置码" path="code">
          <div style="display: flex; gap: 8px; width: 100%">
            <n-input v-model:value="form.code" class="mono" placeholder="XXXX-XXXX" />
            <n-button
              secondary
              type="primary"
              :loading="requestingCode"
              :disabled="cooldown > 0"
              @click="handleRequestCode"
            >
              {{ cooldown > 0 ? `${cooldown}s` : '生成重置码' }}
            </n-button>
          </div>
        </n-form-item>
        <n-form-item label="新密码（≥ 8 位）" path="new_password">
          <n-input
            v-model:value="form.new_password"
            type="password"
            show-password-on="click"
            placeholder="请输入新密码"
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
        <n-button type="primary" block attr-type="submit" :loading="submitting" class="grad-btn">
          确认重置密码
        </n-button>
      </n-form>

      <div class="auth-foot">
        <n-button text type="primary" size="small" @click="router.push('/login')">返回登录</n-button>
      </div>
    </n-card>
  </div>
</template>

<style scoped>
.auth-page {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  position: relative;
}

.theme-btn {
  position: fixed;
  top: 14px;
  right: 16px;
}

.auth-card {
  width: 100%;
  max-width: 410px;
}

.auth-header {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 18px;
}

.auth-logo {
  width: 40px;
  height: 40px;
  border-radius: 11px;
  background: var(--fg-primary-grad);
  color: #fff;
  font-size: 16px;
  font-weight: 800;
  display: flex;
  align-items: center;
  justify-content: center;
  box-shadow: 0 6px 16px -4px rgba(2, 132, 199, 0.45);
  flex-shrink: 0;
}

.auth-title {
  margin: 0;
  font-size: 18px;
  font-weight: 700;
}

.auth-sub {
  font-size: 12.5px;
  color: var(--fg-text-2);
  margin-top: 2px;
}

.grad-btn {
  margin-top: 4px;
  background: var(--fg-primary-grad) !important;
  border: 0 !important;
}

.auth-foot {
  margin-top: 16px;
  text-align: center;
}
</style>
