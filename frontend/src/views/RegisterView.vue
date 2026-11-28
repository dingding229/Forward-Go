<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useMessage, type FormInst, type FormRules } from 'naive-ui'
import { ApiError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore } from '@/stores/theme'
import SvgIcon from '@/components/SvgIcon.vue'

const router = useRouter()
const message = useMessage()
const authStore = useAuthStore()
const themeStore = useThemeStore()

const formRef = ref<FormInst | null>(null)
const loading = ref(false)
const errorText = ref('')

const form = reactive({
  setup_key: '',
  username: 'admin',
  password: '',
  confirm_password: '',
})

const USER_RE = /^[A-Za-z0-9_.-]{3,32}$/

const rules: FormRules = {
  setup_key: [{ required: true, message: '请输入日志中打印的注册密钥', trigger: 'blur' }],
  username: [
    { required: true, message: '请输入管理员用户名', trigger: 'blur' },
    {
      validator: (_rule, val: string) => {
        if (!USER_RE.test((val || '').trim())) return new Error('用户名须为 3–32 位字母、数字或 _ . -')
        return true
      },
      trigger: 'blur',
    },
  ],
  password: [
    { required: true, message: '请设置管理员密码', trigger: 'blur' },
    { min: 8, message: '密码长度至少 8 位', trigger: 'blur' },
    {
      validator: (_rule, val: string) => {
        if (val && new TextEncoder().encode(val).length > 72) return new Error('密码不能超过 72 字节')
        if (val && val.toLowerCase() === form.username.trim().toLowerCase()) return new Error('密码不能与用户名相同')
        return true
      },
      trigger: 'blur',
    },
  ],
  confirm_password: [
    { required: true, message: '请再次输入密码', trigger: 'blur' },
    {
      validator: (_rule, val: string) => {
        if (val !== form.password) return new Error('两次输入的密码不一致')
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

async function handleSubmit() {
  errorText.value = ''
  try {
    await formRef.value?.validate()
  } catch {
    return
  }

  loading.value = true
  try {
    await authStore.register(form.setup_key.trim(), form.username.trim(), form.password)
    message.success('初始化完成，欢迎使用 Forward-Go')
    router.replace('/')
  } catch (err) {
    if (err instanceof ApiError && err.status === 409 && await authStore.checkStatus(true)) {
      message.info('管理员已初始化，请登录')
      router.replace('/login')
    } else {
      errorText.value = err instanceof Error ? err.message : '注册失败'
    }
  } finally {
    loading.value = false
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
          <h1 class="auth-title">Forward-Go</h1>
          <div class="auth-sub">首次初始化管理员账号</div>
        </div>
      </div>

      <div class="hint-strip mono">
        [Forward-Go] 首次注册密钥见面板容器日志（完成注册后立即失效）
      </div>

      <n-alert v-if="errorText" type="error" :bordered="false" style="margin-bottom: 14px">
        {{ errorText }}
      </n-alert>

      <n-form ref="formRef" :model="form" :rules="rules" label-placement="top" size="medium" @submit.prevent="handleSubmit">
        <n-form-item label="注册密钥 (Setup Key)" path="setup_key">
          <n-input v-model:value="form.setup_key" class="mono" placeholder="粘贴日志中的 32 位注册密钥" />
        </n-form-item>
        <n-form-item label="管理员用户名（3–32 位）" path="username">
          <n-input v-model:value="form.username" placeholder="例如 admin" autocomplete="username" />
        </n-form-item>
        <n-form-item label="密码（≥ 8 位）" path="password">
          <n-input
            v-model:value="form.password"
            type="password"
            show-password-on="click"
            placeholder="至少 8 位，不能与用户名相同"
            autocomplete="new-password"
          />
        </n-form-item>
        <n-form-item label="确认密码" path="confirm_password">
          <n-input
            v-model:value="form.confirm_password"
            type="password"
            show-password-on="click"
            placeholder="请再次输入密码"
            autocomplete="new-password"
          />
        </n-form-item>
        <n-button type="primary" block attr-type="submit" :loading="loading" class="grad-btn">
          完成初始化并登录
        </n-button>
      </n-form>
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
  max-width: 420px;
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

.hint-strip {
  padding: 9px 12px;
  border-radius: 8px;
  background: var(--fg-primary-soft);
  color: var(--fg-primary);
  font-size: 12px;
  line-height: 1.5;
  margin-bottom: 16px;
}

.grad-btn {
  margin-top: 4px;
  background: var(--fg-primary-grad) !important;
  border: 0 !important;
}
</style>
