import type { AdminClient, Method } from '@token-plan-gate/ui/client'

export interface Session { authenticated: boolean; csrf?: string }
let csrf = ''
export const sessionExpired = new EventTarget()

export const client: AdminClient = {
  async request<T>(path: string, method: Method = 'GET', body?: unknown) {
    const headers: Record<string, string> = { Accept: 'application/json' }
    if (body !== undefined) headers['Content-Type'] = 'application/json'
    if (method !== 'GET' && csrf) headers['X-CSRF-Token'] = csrf
    const response = await fetch(path, {
      method, headers, body: body === undefined ? undefined : JSON.stringify(body),
      credentials: 'same-origin', cache: 'no-store',
    })
    const raw = await response.text()
    let result
    try { result = raw ? JSON.parse(raw) : undefined } catch { result = undefined }
    if (!response.ok) {
      if (response.status === 401 && path !== '/admin/login') sessionExpired.dispatchEvent(new Event('expired'))
      throw new Error(response.status + ' ' + (result?.error?.message ?? result?.message ?? response.statusText))
    }
    if (typeof result?.csrf === 'string') csrf = result.csrf
    return result as T
  },
}
