export interface RequestRow {
  request_id: string
  model?: string
  time?: string
  stream?: boolean
  status?: string
  http_status?: number | null
  client_ip?: string | null
  input_tokens?: number | null
  output_tokens?: number | null
  cached_tokens?: number | null
  reasoning_tokens?: number | null
  total_tokens?: number | null
  yuan?: number | string | null
  input_yuan?: number | string | null
  output_yuan?: number | string | null
  cache_yuan?: number | string | null
  first_token_ms?: number | null
  duration_ms?: number | null
  peak?: boolean | null
  error?: string | null
}
export interface CapturedContent {
  method?: string
  path?: string
  protocol?: string
  http_status?: number
  headers?: [string, string][] | Record<string, string>
  body?: unknown
  body_truncated?: boolean
  truncated?: boolean
  usage_reported?: boolean
  sse?: { raw?: string; text?: string; data?: string; truncated?: boolean } | string | null
  /** web 版把 SSE 原文存成字符串，截断标记独立放在这一侧。 */
  sse_truncated?: boolean
}
export interface RequestDetail extends RequestRow {
  request?: CapturedContent | null
  response?: CapturedContent | null
}
export interface Filters {
  start_date: string
  end_date: string
  model: string
  client_ip: string
  type: string
}
export interface FilterOptions {
  models?: string[]
  client_ips?: string[]
  oldest?: string
}
export interface RequestList {
  items?: RequestRow[]
  total?: number
  next_cursor?: string | null
  filters?: FilterOptions
  options?: FilterOptions
}
export function emptyFilters(): Filters {
  return { start_date: '', end_date: '', model: '', client_ip: '', type: '' }
}
export function stateLabel(value: string | undefined): string {
  const labels: Record<string, string> = {
    completed: '成功', failed: '失败', error: '失败', interrupted: '中断',
    incomplete: '未完成', cancelled: '已取消', disconnected: '客户端断开',
  }
  return value ? labels[value] ?? value : '—'
}
