import { invoke } from '@tauri-apps/api/core'
import type { AdminClient, Method } from '@token-plan-gate/ui/client'

export const client: AdminClient = {
  request<T>(path: string, method: Method = 'GET', body?: unknown) {
    return invoke<T>('admin_request', { method, path, body: body ?? null })
  },
}
