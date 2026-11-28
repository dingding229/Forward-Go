import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { authApi } from '@/api'
import { clearStoredToken, getStoredToken, setStoredToken } from '@/api/client'

export const useAuthStore = defineStore('auth', () => {
  const token = ref<string>(getStoredToken())
  const username = ref<string>('')
  const loadedMe = ref<boolean>(false)
  const initialized = ref<boolean | null>(null)

  const isAuthenticated = computed(() => Boolean(token.value))

  async function checkStatus(force = false): Promise<boolean> {
    if (initialized.value !== null && !force) return initialized.value
    try {
      const res = await authApi.status()
      if (typeof res?.initialized === 'boolean') initialized.value = res.initialized
      return initialized.value ?? true
    } catch {
      // A transient failure should not cache "registered" and block setup.
      return initialized.value ?? true
    }
  }

  async function register(setupKey: string, user: string, password: string) {
    const res = await authApi.register({ setup_key: setupKey, username: user, password })
    token.value = res.token
    setStoredToken(res.token, res.expires_at)
    username.value = user
    loadedMe.value = true
    initialized.value = true
  }

  async function login(user: string, password: string) {
    const res = await authApi.login({ username: user, password })
    token.value = res.token
    setStoredToken(res.token, res.expires_at)
    username.value = user
    loadedMe.value = true
    initialized.value = true
  }

  async function fetchMe() {
    if (!token.value) return
    const res = await authApi.me()
    username.value = res.username
    loadedMe.value = true
  }

  function logout() {
    token.value = ''
    username.value = ''
    loadedMe.value = false
    clearStoredToken()
  }

  return {
    token,
    username,
    loadedMe,
    initialized,
    isAuthenticated,
    checkStatus,
    register,
    login,
    fetchMe,
    logout,
  }
})
