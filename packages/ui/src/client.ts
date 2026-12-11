import type { InjectionKey } from 'vue'

export type Method = 'GET' | 'POST' | 'PUT' | 'DELETE'
export interface AdminClient {
  request<T>(path: string, method?: Method, body?: unknown): Promise<T>
}
export interface Settings<T> {
  value: T
  revision: number
}
export interface RuntimeStatus {
  running: boolean
  address: string
  host?: string
  port?: number
  uptime_seconds?: number
  error?: string
}

export const adminClient: InjectionKey<AdminClient> = Symbol('adminClient')

export function query(path: string, params: Record<string, string | number | boolean | undefined>): string {
  const search = new URLSearchParams()
  for (const [name, value] of Object.entries(params)) {
    if (value != null && value !== '') search.set(name, String(value))
  }
  return search.size ? path + '?' + search : path
}

export function errorText(error: unknown): string {
  if (error instanceof Error) return error.message
  if (typeof error === 'object' && error && 'message' in error) return String(error.message)
  return String(error)
}

export async function clipboard(value: string): Promise<void> {
  await navigator.clipboard.writeText(value)
}

export function count(value: number | null | undefined): string {
  return value == null ? '—' : Number(value).toLocaleString('zh-CN')
}

export function money(value: number | string | null | undefined, precision = 2): string {
  return value == null ? '—' : '¥' + Number(value).toLocaleString('zh-CN', {
    minimumFractionDigits: precision,
    maximumFractionDigits: precision,
  })
}

export function timeLabel(value: string | null | undefined): string {
  return value?.replace('T', ' ').slice(0, 19) || '—'
}

/** 精确毫秒，用于悬浮提示与详情，弥补紧凑格式丢失的精度。 */
export function duration(value: number | null | undefined): string {
  return value == null ? '—' : count(value) + ' ms'
}

/**
 * 紧凑耗时：列表里一列要同时放首字、总耗时和 TPS，三位数的毫秒和
 * 「1 分 30 秒」这类长文本会把行撑宽。1 秒以下保留毫秒精度，
 * 之后固定两位小数；接近 1 分钟（59.995s）即进位成 `Xm Ys`，
 * 避免出现「60.00s」紧邻「1m 0s」的跳变，也避免 93.42s 这种读不利索的数。
 */
export function compactDuration(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value) || value < 0) return '—'
  if (value < 999.5) return Math.round(value) + 'ms'
  const total = value / 1000
  // 59.999s 这类临界值先按展示精度进位，避免出现「60.00s」紧邻「1m 0s」的跳变。
  if (total < 59.995) return total.toFixed(2) + 's'
  const seconds = Math.round(total)
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${seconds % 60}s`
  return `${Math.floor(seconds / 3600)}h ${Math.floor((seconds % 3600) / 60)}m`
}
