import type { Settings } from '@token-plan-gate/ui/client'

export interface SyncSettings {
  base_url: string
  api_key?: string
  key_set?: boolean
  account_id: number | null
  account_name?: string
  monthly_yuan: number
  usd_cny: number
  calibrate_at: string
  enabled: boolean
  action?: 'connect' | 'confirm_reset'
  reset_cycle?: number
}

export interface SyncDocument extends Settings<SyncSettings> {
  status?: {
    ok?: boolean
    stale?: boolean
    error?: string
    pending_reset?: { cycle_start: number; before: Record<string, string> }
    quota?: { used_usd?: number; limit_usd?: number; remaining_cny?: number; remaining_yuan?: number }
  }
  times?: {
    last_calibration?: string
    next_calibration?: string
    last_reset?: string
    next_reset?: string
    quota_updated_at?: string
  }
}
