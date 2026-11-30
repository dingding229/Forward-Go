export interface AuthStatusResponse {
  initialized: boolean
}

export interface RegisterRequest {
  setup_key: string
  username: string
  password: string
}

export interface LoginRequest {
  username: string
  password: string
}

export interface LoginResponse {
  token: string
  expires_at: number
}

export interface ResetPasswordRequest {
  code: string
  new_password: string
}

export interface ChangePasswordRequest {
  old_password: string
  new_password: string
}

export interface MeResponse {
  username: string
}

export interface NodeSys {
  cpu: number
  mem_used: number
  mem_total: number
  uptime: number
  load1: number
  core_procs?: number
  core_rss?: number
}

export type UpgradeState = 'idle' | 'pending' | 'downloading' | 'installing' | 'done' | 'failed'
export type CoreMode = 'per_rule' | 'merged'

export interface NodeUpgradeStatus {
  state: UpgradeState
  msg: string
  target: string
  updated_at: number
}

export interface IpGeo {
  region?: string
  asn?: number
  as_name?: string
}

export interface NodeItem {
  id: number
  name: string
  remark: string
  token?: string
  online: boolean
  last_seen: number
  agent_version: string
  core_version: string
  core_mode?: CoreMode
  ip: string
  ip_geo?: IpGeo
  ipv4?: string
  ipv6?: string
  ipv4_geo?: IpGeo
  ipv6_geo?: IpGeo
  sys: NodeSys | null
  rule_count: number
  traffic_up: number
  traffic_down: number
  upgrade?: NodeUpgradeStatus | null
  upgrade_available?: boolean
  unhealthy_targets?: number
  created_at: number
}

export interface NodePayload {
  name: string
  remark: string
  core_mode?: CoreMode
}

export interface NodeInstallResponse {
  install: string
  uninstall: string
  arch: string[]
}

export interface BatchUpgradeResponse {
  queued: number
}

export type RuleProtocol = 'tcp' | 'udp' | 'tcp+udp'
export type RuleStatus = 'running' | 'stopped' | 'error' | 'pending'

export interface TargetHealth {
  target: string
  ok: boolean
  latency_ms: number
  checked_at: number
  err: string
}

export interface RuleHealthPoint {
  t: number
  target: string
  latency_ms: number
  ok_ratio: number
}

export interface RuleItem {
  id: number
  node_id: number
  name: string
  listen_port: number
  listen_addr: string
  remote: string
  extra_remotes: string[]
  balance: string
  protocol: RuleProtocol
  listen_transport: string
  remote_transport: string
  enabled: boolean
  conn_log?: boolean
  health_check?: boolean
  failover?: boolean
  targets_health?: TargetHealth[]
  target_geo?: Record<string, IpGeo>
  status: RuleStatus
  status_msg: string
  traffic_up: number
  traffic_down: number
  created_at: number
  updated_at: number
}

export interface RuleCreatePayload {
  node_id: number
  name: string
  listen_port: number
  listen_addr: string
  remote: string
  extra_remotes: string[]
  balance: string
  protocol: RuleProtocol
  listen_transport: string
  remote_transport: string
  enabled: boolean
  conn_log: boolean
  health_check: boolean
  failover: boolean
}

export type RuleUpdatePayload = Omit<RuleCreatePayload, 'node_id'>

export interface StatsOverview {
  node_total: number
  node_online: number
  rule_total: number
  rule_running: number
  traffic_up: number
  traffic_down: number
  today_up: number
  today_down: number
  unhealthy_targets?: number
}

export type TrafficRange = '24h' | '7d' | '30d'

export interface TrafficPoint {
  t: number
  up: number
  down: number
}

export interface TopRuleItem {
  rule_id: number
  rule_name: string
  node_name: string
  up: number
  down: number
}

export interface SystemInfo {
  version: string
  agent_version: string
  core_version: string
  panel_url: string
  latest_version?: string
  update_available?: boolean
}

export interface ChangelogEntry {
  version: string
  date: string
  sections: Record<string, string[]>
}

export interface AutoBackupConfig {
  enabled: boolean
  frequency: 'daily' | 'interval'
  interval_hours: number
  daily_time: string
  retention: number
  include_traffic: boolean
}

export interface AutoBackupFile {
  name: string
  size: number
  created_at: number
}

export interface AutoBackupStatus {
  config: AutoBackupConfig
  timezone: string
  running: boolean
  last_run: number
  last_success: number
  last_result: 'never' | 'success' | 'error'
  last_error: string
  storage_error?: string
  files: AutoBackupFile[]
}

export interface BackupImportResponse {
  nodes: number
  rules: number
}

export interface AuditLogItem {
  id: number
  ts: number
  ip: string
  ip_geo?: IpGeo
  username: string
  action: string
  target_type: string
  target_id: string
  detail: string
  success: boolean
}

export interface AuditLogsResponse {
  total: number
  items: AuditLogItem[]
}

export interface SystemLogItem {
  ts: number
  level: 'info' | 'warn' | 'error' | string
  msg: string
  attrs?: Record<string, unknown>
}

export interface NodeLogLine {
  ts: number
  source: 'agent' | 'core' | string
  rule_id: number
  text: string
}

export interface NodeLogsResponse {
  lines: NodeLogLine[]
}

export interface ConnLogItem {
  id: number
  ts: number
  rule_id: number
  rule_name: string
  node_name: string
  proto: string
  src_ip: string
  ip_geo?: IpGeo
  src_port: number
}

export interface ConnLogsResponse {
  items: ConnLogItem[]
  next_cursor?: string
  has_more: boolean
}

export interface TopIpItem {
  ip: string
  ip_geo?: IpGeo
  count: number
  last_seen: number
}

export interface PanelSettingsUpdate {
  panel_url: string
  trusted_proxies: string
}

export interface PanelSettings extends PanelSettingsUpdate {
  detected_proxies: string[]
  cloudflare_proxy?: boolean
}

export interface RetentionSettings {
  audit_log_days: number
  conn_log_days: number
  traffic_history_days: number
}

export interface IpDataSource {
  key: string
  name: string
  license: string
  url: string
  version: string
  updated_at: number
  size: number
  origin: 'image' | 'downloaded' | string
}

export interface IpDataSettings {
  auto_update: boolean
  interval_days: number
  updating: boolean
  last_check_at: number
  last_error: string
  sources: IpDataSource[]
}

export interface IpDataSettingsUpdate {
  auto_update: boolean
  interval_days: number
}

export type SystemUpdateState = 'idle' | 'checking' | 'downloading' | 'verifying' | 'ready' | 'restarting' | 'failed'

export interface SystemUpdateStatus {
  current: string
  latest: string
  available: boolean
  published_at: number
  notes: string
  release_url: string
  checked_at: number
  auto_check: boolean
  state: SystemUpdateState
  progress: number
  error: string
  running_from: 'image' | 'data' | string
}
