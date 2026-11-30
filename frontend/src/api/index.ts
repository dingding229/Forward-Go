import { request } from './client'
import type {
  AuditLogsResponse,
  AuthStatusResponse,
  BackupImportResponse,
  AutoBackupConfig,
  AutoBackupStatus,
  BatchUpgradeResponse,
  ChangePasswordRequest,
  ChangelogEntry,
  ConnLogsResponse,
  IpDataSettings,
  IpDataSettingsUpdate,
  LoginRequest,
  LoginResponse,
  MeResponse,
  NodeInstallResponse,
  NodeItem,
  NodeLogsResponse,
  NodePayload,
  PanelSettings,
  PanelSettingsUpdate,
  RetentionSettings,
  RegisterRequest,
  ResetPasswordRequest,
  RuleCreatePayload,
  RuleHealthPoint,
  RuleItem,
  RuleUpdatePayload,
  StatsOverview,
  SystemInfo,
  SystemLogItem,
  SystemUpdateStatus,
  TopIpItem,
  TopRuleItem,
  TrafficPoint,
  TrafficRange,
} from '@/types/api'

export const authApi = {
  status() {
    return request<AuthStatusResponse>('/auth/status', { skipAuth: true })
  },
  register(data: RegisterRequest) {
    return request<LoginResponse>('/auth/register', {
      method: 'POST',
      body: data,
      skipAuth: true,
    })
  },
  login(data: LoginRequest) {
    return request<LoginResponse>('/auth/login', {
      method: 'POST',
      body: data,
      skipAuth: true,
    })
  },
  forgot() {
    return request<{ ok: boolean }>('/auth/forgot', {
      method: 'POST',
      skipAuth: true,
    })
  },
  reset(data: ResetPasswordRequest) {
    return request<{ ok: boolean }>('/auth/reset', {
      method: 'POST',
      body: data,
      skipAuth: true,
    })
  },
  me() {
    return request<MeResponse>('/auth/me')
  },
  changePassword(data: ChangePasswordRequest) {
    return request<{ ok: boolean }>('/auth/password', {
      method: 'POST',
      body: data,
    })
  },
}

export const nodesApi = {
  list() {
    return request<NodeItem[]>('/nodes')
  },
  get(id: number) {
    return request<NodeItem>(`/nodes/${id}`)
  },
  create(data: NodePayload) {
    return request<NodeItem>('/nodes', {
      method: 'POST',
      body: data,
    })
  },
  update(id: number, data: NodePayload) {
    return request<NodeItem>(`/nodes/${id}`, {
      method: 'PUT',
      body: data,
    })
  },
  remove(id: number) {
    return request<void>(`/nodes/${id}`, {
      method: 'DELETE',
    })
  },
  resetToken(id: number) {
    return request<NodeItem>(`/nodes/${id}/reset-token`, {
      method: 'POST',
    })
  },
  install(id: number) {
    return request<NodeInstallResponse>(`/nodes/${id}/install`)
  },
  upgrade(id: number) {
    return request<NodeItem>(`/nodes/${id}/upgrade`, {
      method: 'POST',
    })
  },
  batchUpgrade(ids: number[] = []) {
    return request<BatchUpgradeResponse>('/nodes/upgrade', {
      method: 'POST',
      body: { ids },
    })
  },
  logs(id: number, params?: { rule_id?: number; lines?: number; source?: 'core(merged)' }) {
    const qs = new URLSearchParams()
    if (params?.rule_id) qs.set('rule_id', String(params.rule_id))
    if (params?.lines) qs.set('lines', String(params.lines))
    if (params?.source) qs.set('source', params.source)
    const q = qs.toString()
    return request<NodeLogsResponse>(`/nodes/${id}/logs${q ? `?${q}` : ''}`)
  },
}

export const rulesApi = {
  list(nodeId?: number) {
    const query = nodeId ? `?node_id=${nodeId}` : ''
    return request<RuleItem[]>(`/rules${query}`)
  },
  create(data: RuleCreatePayload) {
    return request<RuleItem>('/rules', {
      method: 'POST',
      body: data,
    })
  },
  update(id: number, data: RuleUpdatePayload) {
    return request<RuleItem>(`/rules/${id}`, {
      method: 'PUT',
      body: data,
    })
  },
  remove(id: number) {
    return request<void>(`/rules/${id}`, {
      method: 'DELETE',
    })
  },
  toggle(id: number) {
    return request<RuleItem>(`/rules/${id}/toggle`, {
      method: 'POST',
    })
  },
  resetTraffic(id: number) {
    return request<RuleItem>(`/rules/${id}/reset-traffic`, {
      method: 'POST',
    })
  },
  health(id: number, range: '24h' = '24h') {
    return request<RuleHealthPoint[]>(`/rules/${id}/health?range=${range}`)
  },
}

export const statsApi = {
  overview() {
    return request<StatsOverview>('/stats/overview')
  },
  traffic(params: { range: TrafficRange; node_id?: number; rule_id?: number }) {
    const qs = new URLSearchParams({ range: params.range })
    if (params.node_id) qs.set('node_id', String(params.node_id))
    if (params.rule_id) qs.set('rule_id', String(params.rule_id))
    return request<TrafficPoint[]>(`/stats/traffic?${qs.toString()}`)
  },
  top(range: TrafficRange = '24h', limit = 10) {
    return request<TopRuleItem[]>(`/stats/top?range=${range}&limit=${limit}`)
  },
}

export const systemApi = {
  info() {
    return request<SystemInfo>('/system/info')
  },
  changelog(from?: string, to?: string, signal?: AbortSignal) {
    const qs = new URLSearchParams()
    if (from) qs.set('from', from)
    if (to) qs.set('to', to)
    const q = qs.toString()
    return request<ChangelogEntry[]>(`/system/changelog${q ? `?${q}` : ''}`, { signal })
  },
  updateStatus() {
    return request<SystemUpdateStatus>('/system/update')
  },
  saveUpdateSettings(autoCheck: boolean) {
    return request<SystemUpdateStatus>('/system/update', {
      method: 'PUT',
      body: { auto_check: autoCheck },
    })
  },
  checkUpdate() {
    return request<SystemUpdateStatus>('/system/update/check', {
      method: 'POST',
    })
  },
  applyUpdate(version: string) {
    return request<{ started?: boolean }>('/system/update/apply', {
      method: 'POST',
      body: { version },
    })
  },
}

export const settingsApi = {
  panel() {
    return request<PanelSettings>('/settings/panel')
  },
  savePanel(settings: PanelSettingsUpdate) {
    return request<PanelSettings>('/settings/panel', { method: 'PUT', body: settings })
  },
  retention() {
    return request<RetentionSettings>('/settings/retention')
  },
  saveRetention(settings: RetentionSettings) {
    return request<RetentionSettings>('/settings/retention', { method: 'PUT', body: settings })
  },
  ipdata() {
    return request<IpDataSettings>('/settings/ipdata')
  },
  saveIpdata(settings: IpDataSettingsUpdate) {
    return request<IpDataSettings>('/settings/ipdata', { method: 'PUT', body: settings })
  },
  triggerIpdataUpdate() {
    return request<{ started: boolean }>('/settings/ipdata/update', { method: 'POST' })
  },
}

export const backupApi = {
  autoStatus(signal?: AbortSignal) {
    return request<AutoBackupStatus>('/backup/auto', { signal })
  },
  saveAuto(config: AutoBackupConfig) {
    return request<AutoBackupConfig>('/backup/auto', { method: 'PUT', body: config })
  },
  runAuto() {
    return request<{ running: boolean }>('/backup/auto/run', { method: 'POST' })
  },
  downloadAuto(name: string, password: string) {
    return request<{ blob: Blob; filename: string }>('/backup/auto/download', {
      method: 'POST', body: { name, password }, responseType: 'blob', recheckAuthOn401: true,
    })
  },
  deleteAuto(name: string) {
    return request<{ ok: boolean }>(`/backup/auto/${encodeURIComponent(name)}`, { method: 'DELETE' })
  },
  exportBackup(password: string, includeTraffic: boolean) {
    return request<{ blob: Blob; filename: string }>('/backup/export', {
      method: 'POST',
      body: { password, include_traffic: includeTraffic },
      responseType: 'blob',
      recheckAuthOn401: true,
    })
  },
  importBackup(file: File, password: string) {
    const formData = new FormData()
    formData.append('file', file)
    formData.append('password', password)
    return request<BackupImportResponse>('/backup/import', {
      method: 'POST',
      formData,
      recheckAuthOn401: true,
    })
  },
}

export const logsApi = {
  audit(params: { page?: number; size?: number; action?: string; ip?: string; from?: number; to?: number }) {
    const qs = new URLSearchParams()
    if (params.page) qs.set('page', String(params.page))
    if (params.size) qs.set('size', String(params.size))
    if (params.action) qs.set('action', params.action)
    if (params.ip) qs.set('ip', params.ip)
    if (params.from) qs.set('from', String(params.from))
    if (params.to) qs.set('to', String(params.to))
    return request<AuditLogsResponse>(`/logs/audit?${qs.toString()}`)
  },
  system(params: { level?: string; limit?: number; q?: string }) {
    const qs = new URLSearchParams()
    if (params.level) qs.set('level', params.level)
    if (params.limit) qs.set('limit', String(params.limit))
    if (params.q) qs.set('q', params.q)
    return request<SystemLogItem[]>(`/logs/system?${qs.toString()}`)
  },
  connections(
    params: { node_id?: number; rule_id?: number; ip?: string; from?: number; to?: number; cursor?: string; size?: number },
    signal?: AbortSignal,
  ) {
    const qs = new URLSearchParams()
    if (params.node_id) qs.set('node_id', String(params.node_id))
    if (params.rule_id) qs.set('rule_id', String(params.rule_id))
    if (params.ip) qs.set('ip', params.ip)
    if (params.from) qs.set('from', String(params.from))
    if (params.to) qs.set('to', String(params.to))
    if (params.cursor) qs.set('cursor', params.cursor)
    if (params.size) qs.set('size', String(params.size))
    return request<ConnLogsResponse>(`/logs/connections?${qs.toString()}`, { signal })
  },
  topIps(
    params: { node_id?: number; rule_id?: number; ip?: string; range?: '24h' | '7d'; limit?: number },
    signal?: AbortSignal,
  ) {
    const qs = new URLSearchParams()
    if (params.node_id) qs.set('node_id', String(params.node_id))
    if (params.ip) qs.set('ip', params.ip)
    if (params.rule_id) qs.set('rule_id', String(params.rule_id))
    if (params.range) qs.set('range', params.range)
    if (params.limit) qs.set('limit', String(params.limit))
    return request<TopIpItem[]>(`/logs/connections/top-ips?${qs.toString()}`, { signal })
  },
  clear(kind: 'audit' | 'connections', beforeTs: number) {
    return request<{ ok: boolean; deleted: number }>(`/logs/${kind}?before=${beforeTs}`, {
      method: 'DELETE',
    })
  },
}
