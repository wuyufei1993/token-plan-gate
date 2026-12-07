<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { adminClient, errorText, money, query, timeLabel, type Settings } from '@token-plan-gate/ui/client'
import SettingsNotice from '@token-plan-gate/ui/SettingsNotice.vue'
import { useSettings } from '@token-plan-gate/ui/useSettings'

interface SyncSettings {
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
interface Account { id: number; name: string; platform?: string; status?: string }
interface Quota { used_usd?: number; limit_usd?: number; remaining_yuan?: number; remaining_cny?: number; updated_at?: number | string }
type Status = { ok?: boolean; stale?: boolean; error?: string; pending_reset?: { cycle_start: number; before: Record<string, string> }; last_calibration?: string | number; next_calibration?: string | number; last_reset?: string | number; next_reset?: string | number; quota?: Quota }
const api = inject(adminClient)!
const settings = useSettings<SyncSettings>('sub2api')
const { busy, feedback, conflict, latest } = settings
const draft = reactive<SyncSettings>({ base_url: '', account_id: null, enabled: false, monthly_yuan: 1000, usd_cny: 6.8, calibrate_at: '04:00' })
const accounts = ref<Account[]>([])
const selected = ref<Account>()
const search = ref('')
const accountError = ref('')
const pages = ref(1)
const page = ref(1)
const status = ref<Status>()
const confirm = ref(false)
const timezone = ref<string>()
const quota = computed(() => status.value?.quota)
const connected = computed(() => settings.current.value?.value.key_set)
let timer: number | undefined
let queryNumber = 0

async function load() {
  const saved = await settings.load()
  if (!saved) return
  Object.assign(draft, saved, { api_key: '' })
  selected.value = saved.account_id ? { id: saved.account_id, name: saved.account_name || '#' + saved.account_id } : undefined
  await refreshStatus()
  if (saved.key_set) void readAccounts()
}

async function refreshStatus() {
  if (document.hidden) return
  try {
    const data = await api.request<Settings<SyncSettings> & { status?: Status; timezone?: string }>('/admin/settings/sub2api')
    status.value = data.status
    timezone.value = data.timezone
  } catch (error) { accountError.value = errorText(error) }
}

async function readAccounts(next = 1) {
  const id = ++queryNumber
  accountError.value = ''
  try {
    const result = await api.request<{ items?: Account[]; pages?: number }>(query('/admin/sub2api/accounts', { search: search.value, page: next }))
    if (id !== queryNumber) return
    accounts.value = result.items ?? []
    pages.value = result.pages ?? 1
    page.value = next
  } catch (error) { if (id === queryNumber) accountError.value = errorText(error) }
}

async function connect() {
  const value = { ...draft, action: 'connect' as const }
  if (!value.api_key) delete value.api_key
  if (await settings.save(value)) {
    const saved = settings.current.value?.value
    if (saved) {
      Object.assign(draft, saved, { api_key: '' })
      selected.value = saved.account_id ? { id: saved.account_id, name: saved.account_name || '#' + saved.account_id } : undefined
    }
    await refreshStatus()
    await readAccounts()
  }
}

async function save() {
  const current = settings.current.value?.value
  if (!current) return
  if (await settings.save({ ...draft, base_url: current.base_url, api_key: undefined, account_id: selected.value?.id ?? null })) await refreshStatus()
}

async function confirmReset() {
  const cycle = status.value?.pending_reset?.cycle_start
  const current = settings.current.value?.value
  if (cycle && current && await settings.save({ ...current, action: 'confirm_reset', reset_cycle: cycle })) {
    confirm.value = false
    await refreshStatus()
  }
}

function timestamp(value: string | number | undefined) {
  if (typeof value !== 'number') return timeLabel(value)
  const date = new Date(value * (value >= 1e12 ? 1 : 1000))
  try {
    return new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium', timeZone: timezone.value }).format(date)
  } catch { return date.toISOString().slice(0, 19).replace('T', ' ') }
}
function usd(value: number | undefined) { return value == null ? '—' : '$' + Number(value).toFixed(2) }

onMounted(() => {
  void load()
  timer = window.setInterval(refreshStatus, 30_000)
})
onBeforeUnmount(() => window.clearInterval(timer))
</script>

<template>
  <section class="panel">
    <form class="form-stack" @submit.prevent="connect">
      <h2>连接管理端</h2>
      <div class="form-grid">
        <label>管理地址<input v-model.trim="draft.base_url" type="url" placeholder="http://127.0.0.1:8080" required /></label>
        <label>管理 Key<input v-model.trim="draft.api_key" type="password" autocomplete="new-password" :placeholder="connected ? '已设置，留空沿用' : '尚未设置'" /></label>
      </div>
      <div class="actions"><button class="primary" :disabled="busy || !settings.current.value">连接并验证</button></div>
    </form>
  </section>
  <section v-if="connected || selected" class="panel">
    <div class="section-head"><h2>选择 API Key 账号</h2><small v-if="selected">已选 {{ selected.name }} · #{{ selected.id }}</small></div>
    <form class="search-form" @submit.prevent="readAccounts()"><label>账号名称或 ID<input v-model.trim="search" type="search" /></label><button>搜索</button></form>
    <p v-if="accountError" class="error" role="alert">{{ accountError }}</p>
    <div class="table-scroll"><table><thead><tr><th>账号</th><th>平台</th><th>状态</th><th>选择</th></tr></thead><tbody>
      <tr v-for="account in accounts" :key="account.id"><td>{{ account.name }} <small class="mono">#{{ account.id }}</small></td><td>{{ account.platform || '—' }}</td><td>{{ account.status || '—' }}</td><td><label class="checkbox"><input type="radio" name="account" :checked="selected?.id === account.id" @change="selected = account" />选择</label></td></tr>
      <tr v-if="!accounts.length"><td colspan="4" class="empty">没有可选账号</td></tr>
    </tbody></table></div>
    <div class="table-footer"><small>第 {{ page }} / {{ pages }} 页</small><button :disabled="page <= 1" @click="readAccounts(page - 1)">上一页</button><button :disabled="page >= pages" @click="readAccounts(page + 1)">下一页</button></div>
  </section>
  <section class="panel">
    <form class="form-stack" @submit.prevent="save">
      <h2>校准与重置</h2>
      <div class="form-grid">
        <label>账号月额度（元）<input v-model.number="draft.monthly_yuan" type="number" min="0.01" step="any" required /></label>
        <label>人民币兑美元汇率<input v-model.number="draft.usd_cny" type="number" min="0.01" step="any" required /></label>
        <label>每日校准时刻<input v-model="draft.calibrate_at" type="time" required /></label>
      </div>
      <label class="checkbox"><input v-model="draft.enabled" type="checkbox" />启用同步</label>
      <div class="actions"><button class="primary" :disabled="busy || !selected">保存同步设置</button></div>
      <SettingsNotice :feedback="feedback" :conflict="conflict" :latest="latest" @reload="settings.refreshRevision()" />
    </form>
    <p v-if="status?.error" class="error" role="alert">{{ status.error }}</p>
    <div v-if="status?.pending_reset" class="notice form-stack">
      <p>本次重置待核对。请在 Sub2API 中核对账号的月、日、周用量。</p>
      <code>{{ status.pending_reset.before }}</code>
      <div class="actions">
        <button v-if="!confirm" type="button" @click="confirm = true">标记重置已完成</button>
        <template v-else><span>请确认 Sub2API 已执行本次重置。</span><button type="button" :disabled="busy" @click="confirmReset">确认已完成</button><button type="button" @click="confirm = false">取消</button></template>
      </div>
    </div>
    <dl v-if="status" class="facts-grid">
      <div><dt>账号原生已用 / 上限</dt><dd>{{ usd(quota?.used_usd) }} / {{ usd(quota?.limit_usd) }}</dd></div>
      <div><dt>折合剩余（人民币）</dt><dd>{{ money(quota?.remaining_cny ?? quota?.remaining_yuan) }}</dd></div>
      <div><dt>{{ status.stale || status.ok === false ? '上次成功快照（已过期）' : '额度更新时间' }}</dt><dd>{{ timestamp(quota?.updated_at) }}</dd></div>
      <div><dt>上次 / 下次校准</dt><dd>{{ timestamp(status.last_calibration) }} / {{ timestamp(status.next_calibration) }}</dd></div>
      <div><dt>上次 / 下次重置</dt><dd>{{ timestamp(status.last_reset) }} / {{ timestamp(status.next_reset) }}</dd></div>
    </dl>
  </section>
</template>
