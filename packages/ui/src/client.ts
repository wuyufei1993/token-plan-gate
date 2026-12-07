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

export function duration(value: number | null | undefined): string {
  return value == null ? '—' : count(value) + ' ms'
}
