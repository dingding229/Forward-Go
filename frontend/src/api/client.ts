import router from '@/router'

export class ApiError extends Error {
  status: number
  constructor(message: string, status: number) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

const TOKEN_KEY = 'fg_panel_token'
const EXPIRES_KEY = 'fg_panel_expires'

export function getStoredToken(): string {
  const expiresAt = Number(localStorage.getItem(EXPIRES_KEY))
  if (expiresAt > 0 && expiresAt <= Date.now() / 1000) {
    clearStoredToken()
    return ''
  }
  return localStorage.getItem(TOKEN_KEY) || ''
}

export function setStoredToken(token: string, expiresAt?: number): void {
  if (token) {
    localStorage.setItem(TOKEN_KEY, token)
    if (expiresAt) {
      localStorage.setItem(EXPIRES_KEY, String(expiresAt))
    }
  } else {
    localStorage.removeItem(TOKEN_KEY)
    localStorage.removeItem(EXPIRES_KEY)
  }
}

export function clearStoredToken(): void {
  localStorage.removeItem(TOKEN_KEY)
  localStorage.removeItem(EXPIRES_KEY)
}

let unauthorizedHandler: (() => void) | null = null

export function setUnauthorizedHandler(fn: () => void): void {
  unauthorizedHandler = fn
}

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'DELETE'
  body?: unknown
  formData?: FormData
  responseType?: 'json' | 'blob'
  skipAuth?: boolean
  recheckAuthOn401?: boolean
  signal?: AbortSignal
}

function handleUnauthorized(): never {
  clearStoredToken()
  if (unauthorizedHandler) {
    unauthorizedHandler()
  } else if (router.currentRoute.value.path !== '/login') {
    router.replace({
      path: '/login',
      query: { redirect: router.currentRoute.value.fullPath },
    })
  }
  throw new ApiError('登录已过期，请重新登录', 401)
}

export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  if (import.meta.env.DEV && import.meta.env.VITE_USE_MOCK === 'true') {
    const { mockRequest } = await import('./mock')
    return mockRequest<T>(path, options)
  }

  const headers: Record<string, string> = {}
  if (options.responseType !== 'blob') {
    headers['Accept'] = 'application/json'
  }
  if (options.body !== undefined && !options.formData) {
    headers['Content-Type'] = 'application/json'
  }

  const token = options.skipAuth ? '' : getStoredToken()
  if (token) headers['Authorization'] = `Bearer ${token}`

  const resp = await fetch(`/api${path}`, {
    method: options.method || 'GET',
    headers,
    body: options.formData ? options.formData : options.body !== undefined ? JSON.stringify(options.body) : undefined,
    signal: options.signal,
  })

  if (resp.status === 401 && !options.skipAuth) {
    // Credential-confirmation routes can return 401 while the JWT is valid.
    // Check the session separately, and never clear a newer login's token.
    let expired = true
    if (options.recheckAuthOn401 && token) {
      try {
        const session = await fetch('/api/auth/me', { headers: { Authorization: `Bearer ${token}` }, signal: options.signal })
        expired = session.status === 401
      } catch {
        expired = false
      }
    }
    const current = getStoredToken()
    if (expired && (!current || current === token)) handleUnauthorized()
  }

  if (options.responseType === 'blob') {
    if (!resp.ok) {
      let msg = `请求失败 (${resp.status})`
      try {
        const errJson = await resp.json()
        if (errJson && typeof errJson.error === 'string') msg = errJson.error
      } catch {
        // ignore
      }
      throw new ApiError(msg, resp.status)
    }
    const blob = await resp.blob()
    const cd = resp.headers.get('content-disposition') || ''
    const match = cd.match(/filename="?([^"]+)"?/i)
    return { blob, filename: match ? match[1] : '' } as T
  }

  const text = await resp.text()
  let data: unknown = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = null
    }
  }

  if (!resp.ok) {
    const msg =
      (data && typeof data === 'object' && 'error' in data && typeof (data as { error: unknown }).error === 'string'
        ? (data as { error: string }).error
        : '') || `请求失败 (${resp.status})`
    throw new ApiError(msg, resp.status)
  }

  return data as T
}
