<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useMessage, type FormInst, type FormRules } from 'naive-ui'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore } from '@/stores/theme'
import SvgIcon from '@/components/SvgIcon.vue'

const route = useRoute()
const router = useRouter()
const message = useMessage()
const authStore = useAuthStore()
const themeStore = useThemeStore()

const formRef = ref<FormInst | null>(null)
const loading = ref(false)
const errorText = ref('')

const form = reactive({
  username: '',
  password: '',
})

const rules: FormRules = {
  username: [{ required: true, message: '请输入用户名', trigger: 'blur' }],
  password: [{ required: true, message: '请输入密码', trigger: 'blur' }],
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
    await authStore.login(form.username.trim(), form.password)
    message.success('登录成功')
    const path = route.query.redirect
    const redirect = typeof path === 'string' && path.startsWith('/') && !path.startsWith('//') && !path.includes('\\') ? path : '/'
    router.replace(redirect)
  } catch (err) {
    errorText.value = err instanceof Error ? err.message : '登录失败'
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
          <div class="auth-sub">多服务器端口转发与流量管理</div>
        </div>
      </div>

      <n-alert v-if="errorText" type="error" :bordered="false" style="margin-bottom: 16px">
        {{ errorText }}
      </n-alert>

      <n-form ref="formRef" :model="form" :rules="rules" label-placement="top" @submit.prevent="handleSubmit">
        <n-form-item label="用户名" path="username">
          <n-input v-model:value="form.username" placeholder="请输入用户名（如 admin）" autocomplete="username" />
        </n-form-item>
        <div class="pwd-label-row">
          <span class="pwd-label-text">密码</span>
          <n-button text type="primary" size="tiny" @click="router.push('/forgot')">忘记密码？</n-button>
        </div>
        <n-form-item path="password" :show-label="false">
          <n-input
            v-model:value="form.password"
            type="password"
            show-password-on="click"
            placeholder="请输入密码"
            autocomplete="current-password"
          />
        </n-form-item>
        <n-button type="primary" block attr-type="submit" :loading="loading" class="grad-btn">
          登录面板
        </n-button>
      </n-form>

      <div class="auth-foot">连续失败 5 次同 IP 锁定 10 分钟 · JWT 有效期 7 天</div>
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
  max-width: 390px;
}

.auth-header {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 22px;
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

.pwd-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 6px;
}

.pwd-label-text {
  font-size: 14px;
  line-height: 1.4;
}

.grad-btn {
  margin-top: 6px;
  background: var(--fg-primary-grad) !important;
  border: 0 !important;
}

.auth-foot {
  margin-top: 18px;
  text-align: center;
  font-size: 11.5px;
  color: var(--fg-text-3);
}
</style>
