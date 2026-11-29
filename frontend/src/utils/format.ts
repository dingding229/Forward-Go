import type { IpGeo } from '@/types/api'
const UNITS = ['B', 'KB', 'MB', 'GB', 'TB'] as const

export function formatBytes(bytes: number | null | undefined): string {
  if (bytes == null || Number.isNaN(bytes) || bytes <= 0) return '0 B'
  let value = bytes
  let idx = 0
  while (value >= 1024 && idx < UNITS.length - 1) {
    value /= 1024
    idx++
  }
  if (idx === 0) return `${Math.round(value)} B`
  return `${value.toFixed(2)} ${UNITS[idx]}`
}

export function formatTime(unixSec: number | null | undefined): string {
  if (!unixSec) return '-'
  const d = new Date(unixSec * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export function formatRelativeTime(unixSec: number | null | undefined): string {
  if (!unixSec) return '从未'
  const diff = Math.floor(Date.now() / 1000) - unixSec
  if (diff < 5) return '刚刚'
  if (diff < 60) return `${diff} 秒前`
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  if (diff < 86400 * 30) return `${Math.floor(diff / 86400)} 天前`
  return formatTime(unixSec)
}

export function formatUptime(seconds: number | null | undefined): string {
  if (!seconds || seconds <= 0) return '-'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days}天 ${hours}小时`
  if (hours > 0) return `${hours}小时 ${mins}分`
  return `${mins}分钟`
}

export function formatShortTime(unixSec: number, range: '24h' | '7d' | '30d'): string {
  const d = new Date(unixSec * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  if (range === '24h') {
    return `${pad(d.getHours())}:${pad(d.getMinutes())}`
  }
  if (range === '7d') {
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:00`
  }
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

export async function copyText(text: string): Promise<boolean> {
  if (!text) return false
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Fallback below
  }
  try {
    const textarea = document.createElement('textarea')
    textarea.value = text
    textarea.style.position = 'fixed'
    textarea.style.left = '-9999px'
    textarea.style.top = '-9999px'
    document.body.appendChild(textarea)
    textarea.focus()
    textarea.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(textarea)
    return ok
  } catch {
    return false
  }
}

export function isValidPort(port: number): boolean {
  return Number.isInteger(port) && port >= 1 && port <= 65535
}

const IPV4_RE = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/
const DOMAIN_RE = /^(?=.{1,253}$)(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/
const IPV6_INNER_RE = /^[0-9a-fA-F:]+$/

export function validateHostPort(input: string): boolean {
  const val = input.trim()
  if (!val) return false

  let host = ''
  let portStr = ''

  if (val.startsWith('[')) {
    const closeIdx = val.indexOf(']')
    if (closeIdx <= 1 || val[closeIdx + 1] !== ':') return false
    host = val.slice(1, closeIdx)
    portStr = val.slice(closeIdx + 2)
    if (!host.includes(':') || !IPV6_INNER_RE.test(host)) return false
  } else {
    const lastColon = val.lastIndexOf(':')
    if (lastColon <= 0 || val.indexOf(':') !== lastColon) return false
    host = val.slice(0, lastColon)
    portStr = val.slice(lastColon + 1)
    if (!IPV4_RE.test(host) && !DOMAIN_RE.test(host)) return false
  }

  if (!/^\d{1,5}$/.test(portStr)) return false
  return isValidPort(Number(portStr))
}

export function validateListenAddr(input: string): boolean {
  const val = input.trim()
  if (!val) return true
  if (IPV4_RE.test(val)) return true
  const stripped = val.startsWith('[') && val.endsWith(']') ? val.slice(1, -1) : val
  return stripped.includes(':') && IPV6_INNER_RE.test(stripped)
}

export type BalanceStrategy = '' | 'roundrobin' | 'iphash'

export function parseBalance(balance: string): { strategy: BalanceStrategy; weights: string } {
  const trimmed = (balance || '').trim()
  if (!trimmed) return { strategy: '', weights: '' }
  const match = trimmed.match(/^(roundrobin|iphash)(?:\s*:\s*(.*))?$/i)
  if (!match) return { strategy: '', weights: '' }
  return {
    strategy: match[1].toLowerCase() as BalanceStrategy,
    weights: (match[2] || '').trim(),
  }
}

export function buildBalance(strategy: BalanceStrategy, weights: string, targetCount: number): string {
  if (!strategy || targetCount <= 1) return ''
  const cleaned = weights
    .split(/[,\s]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  if (cleaned.length === 0) {
    return `${strategy}: ${Array(targetCount).fill('1').join(', ')}`
  }
  return `${strategy}: ${cleaned.join(', ')}`
}

export function formatUpgradeFailReason(msg: string | null | undefined): string {
  const raw = (msg || '').trim()
  if (!raw) return '更新失败，已自动回滚'
  if (/sig|signature|ed25519|验签|签名/i.test(raw)) {
    return '签名校验失败，已拒绝更新'
  }
  return raw
}

export function asnLabel(geo?: IpGeo): string {
  return [geo?.asn ? `AS${geo.asn}` : '', geo?.as_name].filter(Boolean).join(' ')
}
