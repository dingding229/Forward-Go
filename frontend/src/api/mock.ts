import { ApiError, type RequestOptions } from './client'
import type {
  AuditLogItem,
  AutoBackupConfig,
  AutoBackupStatus,
  ChangelogEntry,
  ConnLogItem,
  CoreMode,
  IpDataSettings,
  IpDataSettingsUpdate,
  NodeItem,
  NodeLogLine,
  PanelSettings,
  PanelSettingsUpdate,
  RetentionSettings,
  RuleHealthPoint,
  RuleItem,
  SystemLogItem,
  SystemUpdateStatus,
  TopIpItem,
  TrafficPoint,
  TrafficRange,
} from '@/types/api'

const now = () => Math.floor(Date.now() / 1000)

let nextNodeId = 5
let nextRuleId = 5
let isInitialized = true

let mockPanel: PanelSettings = { panel_url: 'http://panel.example.test:18888', trusted_proxies: '', detected_proxies: ['127.0.0.1', '::1', '172.31.0.1'], cloudflare_proxy: true }
let mockRetention: RetentionSettings = { audit_log_days: 90, conn_log_days: 7, traffic_history_days: 90 }
let mockIpData: IpDataSettings = {
  auto_update: true,
  interval_days: 30,
  updating: false,
  last_check_at: now() - 3600 * 6,
  last_error: '',
  sources: [
    {
      key: 'ip2region',
      name: 'ip2region',
      license: 'Apache-2.0',
      url: 'https://github.com/lionsoul2014/ip2region',
      version: '2026-11-01',
      updated_at: now() - 86400 * 5,
      size: 11_000_000,
      origin: 'image',
    },
    {
      key: 'dbip_asn',
      name: 'IP to ASN Lite by DB-IP',
      license: 'CC BY 4.0',
      url: 'https://db-ip.com/',
      version: '2026-11',
      updated_at: now() - 86400 * 2,
      size: 8_000_000,
      origin: 'downloaded',
    },
  ],
}
let mockSystemUpdate: SystemUpdateStatus = {
  current: '2.3.3',
  latest: '2.4.0',
  available: true,
  published_at: now() - 3600 * 18,
  notes: '### 新功能\n- 面板支持在线签名校验升级与升级前自动备份数据库\n- 离线 IP 数据支持定时与手动在线更新\n- 节点支持双栈 IPv4/IPv6 与归属地悬停展示\n\n### 修复\n- 优化规则表节点列宽度与窄屏体验',
  release_url: 'https://github.com/dingding229/Forward-Go/releases/tag/v2.4.0',
  checked_at: now() - 600,
  auto_check: true,
  state: 'idle',
  progress: 0,
  error: '',
  running_from: 'image',
}

const mockAutoBackup: AutoBackupStatus = {
  config: { enabled: true, frequency: 'daily', interval_hours: 24, daily_time: '03:00', retention: 7, include_traffic: true },
  timezone: 'Asia/Shanghai', running: false, last_run: 0, last_success: 0, last_result: 'never', last_error: '', files: [],
}

const mockNodes: NodeItem[] = [
  {
    id: 1,
    name: '香港-CN2',
    remark: '主力中转节点',
    token: '<mock-node-token>',
    online: true,
    last_seen: now() - 4,
    agent_version: '2.0.0',
    core_version: '2.9.6',
    core_mode: 'per_rule',
    ip: '45.120.11.22',
    ipv4: '45.120.11.22',
    ipv6: '2400:8902::f03c:93ff:fe11:2233',
    ipv4_geo: { region: '中国 香港', asn: 4809, as_name: 'China Telecom Next Carrying Network' },
    ipv6_geo: { region: '中国 香港', asn: 4809, as_name: 'China Telecom Next Carrying Network' },
    sys: { cpu: 12.4, mem_used: 1_800_000_000, mem_total: 4_294_967_296, uptime: 864200, load1: 0.14, core_procs: 2, core_rss: 18_400_000 },
    rule_count: 2,
    traffic_up: 18_420_000_000,
    traffic_down: 64_150_000_000,
    upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
    upgrade_available: false,
    unhealthy_targets: 1,
    created_at: now() - 86400 * 14,
  },
  {
    id: 2,
    name: '东京-BGP',
    remark: '合并模式高密节点',
    token: '<mock-node-token>',
    online: true,
    last_seen: now() - 6,
    agent_version: '1.9.4',
    core_version: '2.9.6',
    core_mode: 'merged',
    ip: '103.88.45.19',
    ipv4: '103.88.45.19',
    ipv6: '',
    ipv4_geo: { region: '日本 东京', asn: 20473, as_name: 'The Constant Company, LLC' },
    sys: { cpu: 6.8, mem_used: 730_000_000, mem_total: 2_147_483_648, uptime: 520000, load1: 0.08, core_procs: 1, core_rss: 9_600_000 },
    rule_count: 1,
    traffic_up: 9_120_000_000,
    traffic_down: 29_850_000_000,
    upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
    upgrade_available: true,
    unhealthy_targets: 0,
    created_at: now() - 86400 * 7,
  },
  {
    id: 3,
    name: '新加坡-01',
    remark: '亚太分流（验签失败示例）',
    token: '<mock-node-token>',
    online: true,
    last_seen: now() - 3,
    agent_version: '1.9.4',
    core_version: '2.9.6',
    core_mode: 'per_rule',
    ip: '2602:f732:2:1c::a',
    ipv4: '',
    ipv6: '2602:f732:2:1c::a',
    ipv6_geo: { region: '新加坡', asn: 136907, as_name: 'HUAWEI INTERNATIONAL PTE. LTD.' },
    sys: { cpu: 18.2, mem_used: 1_550_000_000, mem_total: 2_147_483_648, uptime: 310000, load1: 0.42, core_procs: 1, core_rss: 11_200_000 },
    rule_count: 108,
    traffic_up: 4_120_000_000,
    traffic_down: 12_950_000_000,
    upgrade: { state: 'failed', msg: 'ed25519 signature verify failed', target: '2.0.0', updated_at: now() - 60 },
    upgrade_available: true,
    unhealthy_targets: 0,
    created_at: now() - 86400 * 5,
  },
  {
    id: 4,
    name: '洛杉矶-备用',
    remark: '冷备机器',
    token: '<mock-node-token>',
    online: false,
    last_seen: now() - 3600 * 3,
    agent_version: '1.9.2',
    core_version: '2.9.6',
    core_mode: 'per_rule',
    ip: '23.94.18.102',
    sys: null,
    rule_count: 0,
    traffic_up: 1_120_000_000,
    traffic_down: 3_850_000_000,
    upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
    upgrade_available: false,
    unhealthy_targets: 0,
    created_at: now() - 86400 * 10,
  },
]

const mockRules: RuleItem[] = [
  {
    id: 1,
    node_id: 1,
    name: '香港中转-443',
    listen_port: 30001,
    listen_addr: '0.0.0.0',
    remote: '1.2.3.4:443',
    extra_remotes: ['5.6.7.8:443'],
    balance: 'roundrobin: 2, 1',
    protocol: 'tcp+udp',
    listen_transport: '',
    remote_transport: '',
    enabled: true,
    conn_log: true,
    health_check: true,
    failover: true,
    targets_health: [
      { target: '1.2.3.4:443', ok: true, latency_ms: 18, checked_at: now() - 12, err: '' },
      { target: '5.6.7.8:443', ok: false, latency_ms: 0, checked_at: now() - 12, err: 'dial tcp 5.6.7.8:443: i/o timeout' },
    ],
    status: 'running',
    status_msg: '',
    traffic_up: 12_300_000_000,
    traffic_down: 45_200_000_000,
    created_at: now() - 86400 * 10,
    updated_at: now() - 600,
  },
  {
    id: 2,
    node_id: 1,
    name: 'SSH 跳板',
    listen_port: 30002,
    listen_addr: '0.0.0.0',
    remote: '10.0.0.5:22',
    extra_remotes: [],
    balance: '',
    protocol: 'tcp',
    listen_transport: '',
    remote_transport: '',
    enabled: true,
    conn_log: false,
    health_check: true,
    failover: false,
    targets_health: [
      { target: '10.0.0.5:22', ok: true, latency_ms: 4, checked_at: now() - 15, err: '' },
    ],
    status: 'running',
    status_msg: '',
    traffic_up: 4_120_000_000,
    traffic_down: 12_950_000_000,
    created_at: now() - 86400 * 5,
    updated_at: now() - 1200,
  },
  {
    id: 3,
    node_id: 2,
    name: '游戏加速-UDP',
    listen_port: 30010,
    listen_addr: '0.0.0.0',
    remote: '203.0.113.8:27015',
    extra_remotes: [],
    balance: '',
    protocol: 'udp',
    listen_transport: '',
    remote_transport: '',
    enabled: true,
    conn_log: true,
    health_check: true,
    failover: false,
    targets_health: [
      { target: '203.0.113.8:27015', ok: true, latency_ms: 32, checked_at: now() - 18, err: '' },
    ],
    status: 'running',
    status_msg: '',
    traffic_up: 9_120_000_000,
    traffic_down: 29_850_000_000,
    created_at: now() - 86400 * 6,
    updated_at: now() - 3600,
  },
  {
    id: 4,
    node_id: 3,
    name: 'IPv6 出口',
    listen_port: 30022,
    listen_addr: '0.0.0.0',
    remote: '[2001:db8::1]:8443',
    extra_remotes: [],
    balance: '',
    protocol: 'tcp',
    listen_transport: '',
    remote_transport: '',
    enabled: true,
    conn_log: false,
    health_check: false,
    failover: false,
    targets_health: [],
    status: 'error',
    status_msg: 'failed to bind 0.0.0.0:30022: Address already in use',
    traffic_up: 0,
    traffic_down: 0,
    created_at: now() - 86400 * 2,
    updated_at: now() - 100,
  },
]

const mockChangelog: ChangelogEntry[] = [
  {
    version: 'v2.0.0',
    date: '2026-11-29',
    sections: {
      新功能: [
        '新增目标 TCP 健康检查与自动故障转移（连续 3 次失败摘除、2 次成功恢复）',
        '支持节点合并单进程运行模式，大幅降低百条以上规则的内存占用',
        '新增四类日志中心：操作审计、系统日志、节点运行日志、规则连接日志',
      ],
      修复: ['修复节点重启后偶发规则状态不同步的问题'],
      性能: ['优化转发内核配置热重载与 nftables 计数采集开销'],
      安全: ['安装与更新校验 SHA-256，候选程序启动异常时回滚'],
    },
  },
]

const mockAuditLogs: AuditLogItem[] = [
  { id: 1, ts: now() - 120, ip: '203.0.113.42', username: 'admin', action: 'rule.update', target_type: 'rule', target_id: '1', detail: '更新转发规则「香港中转-443」，开启连接日志与故障转移', success: true },
  { id: 2, ts: now() - 480, ip: '203.0.113.42', username: 'admin', action: 'node.upgrade', target_type: 'node', target_id: '3', detail: '下发 fwd-agent 2.0.0 升级任务至「新加坡-01」', success: true },
  { id: 3, ts: now() - 1800, ip: '198.51.100.9', username: 'admin', action: 'backup.export', target_type: 'backup', target_id: '', detail: '导出全量配置备份（含小时级流量数据）', success: true },
  { id: 4, ts: now() - 3600, ip: '45.90.12.88', username: 'admin', action: 'auth.login', target_type: 'auth', target_id: '', detail: '密码错误（当前 IP 连续失败 2 / 5 次）', success: false },
]

const mockSystemLogs: SystemLogItem[] = [
  { ts: now() - 30, level: 'info', msg: 'rule synced to node', attrs: { node_id: 1, revision: 42, rules: 2 } },
  { ts: now() - 180, level: 'info', msg: '首次初始化完成，注册密钥: **** 已自动作废', attrs: { module: 'auth', user: 'admin' } },
  { ts: now() - 420, level: 'warn', msg: 'target unhealthy, failover removed target', attrs: { rule_id: 1, target: '5.6.7.8:443' } },
  { ts: now() - 900, level: 'error', msg: 'node upgrade failed: signature verify failed', attrs: { node_id: 3 } },
]

const mockNodeLogs: NodeLogLine[] = [
  { ts: now() - 20, source: 'agent', rule_id: 0, text: 'received sync revision=42, applying 2 enabled rules' },
  { ts: now() - 18, source: 'core(merged)', rule_id: 0, text: 'merged core started with 2 endpoints (RSS 9.6 MB)' },
  { ts: now() - 10, source: 'agent', rule_id: 0, text: 'nftables table inet fwd_agent reconciled' },
  { ts: now() - 4, source: 'agent', rule_id: 0, text: 'report seq=1842 acked (traffic_items=2, conns=38, dropped=0)' },
]

const mockConnLogs: ConnLogItem[] = [
  { id: 1, ts: now() - 12, rule_id: 1, rule_name: '香港中转-443', node_name: '香港-CN2', proto: 'tcp', src_ip: '114.242.19.88', src_port: 58312 },
  { id: 2, ts: now() - 19, rule_id: 3, rule_name: '游戏加速-UDP', node_name: '东京-BGP', proto: 'udp', src_ip: '183.192.44.105', src_port: 49104 },
  { id: 3, ts: now() - 45, rule_id: 1, rule_name: '香港中转-443', node_name: '香港-CN2', proto: 'tcp', src_ip: '183.192.44.105', src_port: 51280 },
]

const mockTopIps: TopIpItem[] = [
  { ip: '114.242.19.88', count: 1428, last_seen: now() - 12 },
  { ip: '183.192.44.105', count: 864, last_seen: now() - 19 },
  { ip: '221.130.33.19', count: 412, last_seen: now() - 98 },
]

function buildTraffic(range: TrafficRange): TrafficPoint[] {
  const count = range === '24h' ? 24 : range === '7d' ? 168 : 30
  const step = range === '30d' ? 86400 : 3600
  const base = Math.floor(now() / step) * step
  const pts: TrafficPoint[] = []
  for (let i = count - 1; i >= 0; i--) {
    const t = base - i * step
    const factor = 0.5 + 0.5 * Math.sin(i * 0.45)
    pts.push({
      t,
      up: Math.round((80_000_000 + factor * 180_000_000) * (range === '30d' ? 18 : 1)),
      down: Math.round((220_000_000 + factor * 480_000_000) * (range === '30d' ? 18 : 1)),
    })
  }
  return pts
}

function buildRuleHealth(rule: RuleItem): RuleHealthPoint[] {
  const targets = [rule.remote, ...(rule.extra_remotes || [])]
  const pts: RuleHealthPoint[] = []
  const base = Math.floor(now() / 3600) * 3600
  for (let i = 23; i >= 0; i--) {
    const t = base - i * 3600
    targets.forEach((target, idx) => {
      const isBad = idx === 1 && i < 4
      pts.push({
        t,
        target,
        latency_ms: isBad ? 0 : Math.round(14 + idx * 12 + 6 * Math.sin(i * 0.5 + idx)),
        ok_ratio: isBad ? 0 : 1,
      })
    })
  }
  return pts
}

export async function mockRequest<T>(path: string, options: RequestOptions = {}): Promise<T> {
  await new Promise((r) => setTimeout(r, 90))
  const method = options.method || 'GET'
  const [pathname, queryStr] = path.split('?')
  const params = new URLSearchParams(queryStr || '')

  if (pathname === '/auth/status') return { initialized: isInitialized } as T
  if (pathname === '/auth/register' && method === 'POST') {
    isInitialized = true
    return { token: 'mock-jwt-token', expires_at: now() + 86400 * 7 } as T
  }
  if (pathname === '/auth/login' && method === 'POST') {
    const body = options.body as { username?: string; password?: string }
    if (!body?.username || !body?.password) throw new ApiError('用户名或密码错误', 401)
    return { token: 'mock-jwt-token', expires_at: now() + 86400 * 7 } as T
  }
  if (pathname === '/auth/forgot' && method === 'POST') return { ok: true } as T
  if (pathname === '/auth/reset' && method === 'POST') return { ok: true } as T
  if (pathname === '/auth/me') return { username: 'admin' } as T
  if (pathname === '/auth/password' && method === 'POST') return { ok: true } as T

  if (pathname === '/system/info') {
    return {
      version: '2.0.0-mock',
      agent_version: '2.0.0',
      core_version: '2.9.6',
      panel_url: mockPanel.panel_url,
      latest_version: '2.1.0',
      update_available: true,
    } as T
  }
  if (pathname === '/system/changelog') {
    return mockChangelog as T
  }
  if (pathname === '/settings/panel' && method === 'GET') return { ...mockPanel } as T
  if (pathname === '/settings/panel' && method === 'PUT') {
    mockPanel = { ...mockPanel, ...options.body as PanelSettingsUpdate }
    return { ...mockPanel } as T
  }
  if (pathname === '/settings/retention' && method === 'GET') return { ...mockRetention } as T
  if (pathname === '/settings/retention' && method === 'PUT') {
    mockRetention = { ...options.body as RetentionSettings }
    return { ...mockRetention } as T
  }
  if (pathname === '/settings/ipdata' && method === 'GET') return structuredClone(mockIpData) as T
  if (pathname === '/settings/ipdata' && method === 'PUT') {
    const body = options.body as IpDataSettingsUpdate
    mockIpData.auto_update = Boolean(body.auto_update)
    mockIpData.interval_days = body.interval_days === 7 ? 7 : 30
    return structuredClone(mockIpData) as T
  }
  if (pathname === '/settings/ipdata/update' && method === 'POST') {
    if (mockIpData.updating) throw new ApiError('离线 IP 数据正在更新中', 409)
    mockIpData.updating = true
    mockIpData.last_error = ''
    setTimeout(() => {
      mockIpData.updating = false
      mockIpData.last_check_at = now()
      mockIpData.sources = mockIpData.sources.map((s) => ({ ...s, updated_at: now(), origin: 'downloaded' }))
    }, 1200)
    return { started: true } as T
  }
  if (pathname === '/system/update' && method === 'GET') return { ...mockSystemUpdate } as T
  if (pathname === '/system/update' && method === 'PUT') {
    const body = options.body as { auto_check: boolean }
    mockSystemUpdate.auto_check = Boolean(body.auto_check)
    return { ...mockSystemUpdate } as T
  }
  if (pathname === '/system/update/check' && method === 'POST') {
    mockSystemUpdate.checked_at = now()
    return { ...mockSystemUpdate } as T
  }
  if (pathname === '/system/update/apply' && method === 'POST') {
    mockSystemUpdate.state = 'downloading'
    mockSystemUpdate.progress = 35
    mockSystemUpdate.error = ''
    setTimeout(() => {
      mockSystemUpdate.state = 'verifying'
      mockSystemUpdate.progress = 100
    }, 1200)
    setTimeout(() => {
      mockSystemUpdate.state = 'restarting'
    }, 2400)
    return { started: true } as T
  }
  if (pathname === '/backup/auto' && method === 'GET') return structuredClone(mockAutoBackup) as T
  if (pathname === '/backup/auto' && method === 'PUT') {
    mockAutoBackup.config = options.body as AutoBackupConfig
    return mockAutoBackup.config as T
  }
  if (pathname === '/backup/auto/run' && method === 'POST') {
    if (mockAutoBackup.running) throw new ApiError('已有备份正在执行', 409)
    mockAutoBackup.running = true
    setTimeout(() => {
      const stamp = new Date().toISOString().replace(/[-:]/g, '').replace('T', '-').slice(0, 15)
      const name = `forward-go-backup-${stamp}.json.gz`
      mockAutoBackup.files = [{ name, created_at: now(), size: 1357 }, ...mockAutoBackup.files.filter((file) => file.name !== name)].slice(0, mockAutoBackup.config.retention)
      Object.assign(mockAutoBackup, { running: false, last_run: now(), last_success: now(), last_result: 'success' })
    }, 600)
    return { running: true } as T
  }
  if (pathname === '/backup/auto/download' && method === 'POST') {
    const { name, password } = options.body as { name: string; password: string }
    if (!password) throw new ApiError('管理员密码错误', 401)
    if (!mockAutoBackup.files.some((file) => file.name === name)) throw new ApiError('备份文件不存在', 404)
    const payload = JSON.stringify({ format: 'forward-go-backup', version: 1, created_at: now(), nodes: mockNodes, rules: mockRules, settings: {} })
    return { blob: new Blob([payload], { type: 'application/json' }), filename: name.replace(/\.gz$/, '') } as T
  }
  if (pathname.startsWith('/backup/auto/') && method === 'DELETE') {
    const name = decodeURIComponent(pathname.slice('/backup/auto/'.length))
    mockAutoBackup.files = mockAutoBackup.files.filter((file) => file.name !== name)
    return { ok: true } as T
  }
  if (pathname === '/backup/export' && method === 'POST') {
    const payload = JSON.stringify({ format: 'forward-go-backup', version: 1, created_at: now(), nodes: mockNodes, rules: mockRules }, null, 2)
    return { blob: new Blob([payload], { type: 'application/json' }), filename: 'forward-go-backup-mock.json' } as T
  }
  if (pathname === '/backup/import' && method === 'POST') {
    return { nodes: mockNodes.length, rules: mockRules.length } as T
  }

  if (pathname === '/stats/overview') {
    const unhealthy = mockRules.reduce((s, r) => s + (r.targets_health?.filter((h) => !h.ok).length || 0), 0)
    return {
      node_total: mockNodes.length,
      node_online: mockNodes.filter((n) => n.online).length,
      rule_total: mockRules.length,
      rule_running: mockRules.filter((r) => r.status === 'running').length,
      traffic_up: mockRules.reduce((s, r) => s + r.traffic_up, 0),
      traffic_down: mockRules.reduce((s, r) => s + r.traffic_down, 0),
      today_up: 5_180_000_000,
      today_down: 13_240_000_000,
      unhealthy_targets: unhealthy,
    } as T
  }
  if (pathname === '/stats/traffic') return buildTraffic((params.get('range') || '24h') as TrafficRange) as T
  if (pathname === '/stats/top') {
    return mockRules
      .map((r) => ({
        rule_id: r.id,
        rule_name: r.name,
        node_name: mockNodes.find((n) => n.id === r.node_id)?.name || '-',
        up: r.traffic_up,
        down: r.traffic_down,
      }))
      .sort((a, b) => b.up + b.down - (a.up + a.down)) as T
  }

  if (pathname === '/logs/audit' && method === 'GET') return { total: mockAuditLogs.length, items: mockAuditLogs } as T
  if (pathname === '/logs/audit' && method === 'DELETE') return { ok: true, deleted: 0 } as T
  if (pathname === '/logs/system' && method === 'GET') {
    const lvl = (params.get('level') || '').toLowerCase()
    const q = (params.get('q') || '').toLowerCase()
    return mockSystemLogs.filter((l) => (!lvl || l.level === lvl) && (!q || l.msg.toLowerCase().includes(q))) as T
  }
  if (pathname === '/logs/connections' && method === 'GET') return { total: mockConnLogs.length, items: mockConnLogs } as T
  if (pathname === '/logs/connections' && method === 'DELETE') return { ok: true, deleted: 0 } as T
  if (pathname === '/logs/connections/top-ips' && method === 'GET') return mockTopIps as T

  if (pathname === '/nodes' && method === 'GET') return mockNodes.map(({ token: _t, ...rest }) => rest) as T
  if (pathname === '/nodes/upgrade' && method === 'POST') {
    let queued = 0
    for (const n of mockNodes) {
      if (n.online && n.upgrade_available) {
        n.upgrade = { state: 'downloading', msg: '', target: '2.0.0', updated_at: now() }
        queued++
      }
    }
    return { queued } as T
  }
  if (pathname === '/nodes' && method === 'POST') {
    const body = options.body as { name: string; remark: string; core_mode?: CoreMode }
    const item: NodeItem = {
      id: nextNodeId++,
      name: body.name,
      remark: body.remark || '',
      token: Math.random().toString(16).slice(2) + Math.random().toString(16).slice(2),
      online: false,
      last_seen: 0,
      agent_version: '',
      core_version: '',
      core_mode: body.core_mode || 'per_rule',
      ip: '',
      sys: null,
      rule_count: 0,
      traffic_up: 0,
      traffic_down: 0,
      upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
      upgrade_available: false,
      unhealthy_targets: 0,
      created_at: now(),
    }
    mockNodes.push(item)
    return item as T
  }

  const nodeMatch = pathname.match(/^\/nodes\/(\d+)(?:\/(install|reset-token|upgrade|logs))?$/)
  if (nodeMatch) {
    const id = Number(nodeMatch[1])
    const sub = nodeMatch[2]
    const node = mockNodes.find((n) => n.id === id)
    if (!node) throw new ApiError('节点不存在', 404)
    if (!sub && method === 'GET') return node as T
    if (!sub && method === 'PUT') {
      const body = options.body as { name: string; remark: string; core_mode?: CoreMode }
      node.name = body.name
      node.remark = body.remark || ''
      if (body.core_mode) node.core_mode = body.core_mode
      return node as T
    }
    if (!sub && method === 'DELETE') {
      const idx = mockNodes.findIndex((n) => n.id === id)
      if (idx >= 0) mockNodes.splice(idx, 1)
      return undefined as T
    }
    if (sub === 'reset-token' && method === 'POST') {
      node.token = Math.random().toString(16).slice(2) + Math.random().toString(16).slice(2)
      return node as T
    }
    if (sub === 'upgrade' && method === 'POST') {
      node.upgrade = { state: 'downloading', msg: '', target: '2.0.0', updated_at: now() }
      return node as T
    }
    if (sub === 'logs' && method === 'GET') {
      if (!node.online) throw new ApiError('节点离线', 409)
      return { lines: mockNodeLogs } as T
    }
    if (sub === 'install' && method === 'GET') {
      return {
        install: `curl -fsSL ${mockPanel.panel_url}/agent/install.sh | bash -s -- --panel ${mockPanel.panel_url} --token ${node.token}`,
        uninstall: `curl -fsSL ${mockPanel.panel_url}/agent/install.sh | bash -s -- --uninstall`,
        arch: ['amd64', 'arm64'],
      } as T
    }
  }

  if (pathname === '/rules' && method === 'GET') {
    const nid = Number(params.get('node_id'))
    return (nid ? mockRules.filter((r) => r.node_id === nid) : mockRules) as T
  }
  if (pathname === '/rules' && method === 'POST') {
    const body = options.body as Omit<RuleItem, 'id' | 'status' | 'status_msg' | 'traffic_up' | 'traffic_down' | 'created_at' | 'updated_at'>
    const item: RuleItem = {
      ...body,
      conn_log: body.conn_log ?? true,
      id: nextRuleId++,
      status: body.enabled ? 'running' : 'stopped',
      status_msg: '',
      traffic_up: 0,
      traffic_down: 0,
      targets_health: [],
      created_at: now(),
      updated_at: now(),
    }
    mockRules.push(item)
    return item as T
  }

  const ruleMatch = pathname.match(/^\/rules\/(\d+)(?:\/(toggle|reset-traffic|health))?$/)
  if (ruleMatch) {
    const id = Number(ruleMatch[1])
    const sub = ruleMatch[2]
    const rule = mockRules.find((r) => r.id === id)
    if (!rule) throw new ApiError('规则不存在', 404)
    if (sub === 'health' && method === 'GET') return buildRuleHealth(rule) as T
    if (!sub && method === 'PUT') {
      Object.assign(rule, options.body, { updated_at: now() })
      rule.status = rule.enabled ? 'running' : 'stopped'
      return rule as T
    }
    if (!sub && method === 'DELETE') {
      const idx = mockRules.findIndex((r) => r.id === id)
      if (idx >= 0) mockRules.splice(idx, 1)
      return undefined as T
    }
    if (sub === 'toggle' && method === 'POST') {
      rule.enabled = !rule.enabled
      rule.status = rule.enabled ? 'running' : 'stopped'
      return rule as T
    }
    if (sub === 'reset-traffic' && method === 'POST') {
      rule.traffic_up = 0
      rule.traffic_down = 0
      return rule as T
    }
  }

  throw new ApiError(`Mock 未实现: ${method} ${path}`, 404)
}
