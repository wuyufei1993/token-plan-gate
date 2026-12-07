<script setup lang="ts">
import { computed, inject, onMounted, reactive, ref } from 'vue'
import SettingsNotice from './SettingsNotice.vue'
import { adminClient, money, timeLabel } from './client'
import { useSettings } from './useSettings'

interface Budget {
  monthly_yuan: number | string
  reset_day: number
  reset_time: string
  remaining_yuan?: number
  balance_adjustment?: { yuan: number | string; at_us: number } | null
}

interface Cycle { start_ts: number; end_ts: number; end?: string; reset_day: number; reset_time: string }

const props = defineProps<{ onboardingForm?: string; desktop?: boolean }>()
const emit = defineEmits<{ saved: [] }>()
const api = inject(adminClient)!
const settings = useSettings<Budget>('budget')
const { busy, feedback, conflict, latest } = settings
const canSave = computed(() => !busy.value && !!settings.current.value)
defineExpose({ canSave })
const draft = reactive<Budget>({ monthly_yuan: 0, reset_day: 1, reset_time: '00:00:00' })
const editedRemaining = ref<number | ''>()
const cycle = ref<Cycle>()
const currentRemaining = ref<number | string>()
const now = ref('')
const pad = (value: number) => String(value).padStart(2, '0')
const normalizeResetTime = (value: string) => value.length === 5 ? value + ':00' : value
const loadedRemaining = computed(() => {
  if (props.desktop) return currentRemaining.value == null ? '' : Number(currentRemaining.value)
  const adjustment = settings.current.value?.value.balance_adjustment
  if (!adjustment) return ''
  if (cycle.value) {
    const time = adjustment.at_us / 1_000_000
    if (time < cycle.value.start_ts || time >= cycle.value.end_ts) return ''
  }
  return Number(adjustment.yuan)
})
const remaining = computed({
  get: () => editedRemaining.value ?? loadedRemaining.value,
  set: value => { editedRemaining.value = value },
})
const remainingToSave = computed(() => {
  const edited = editedRemaining.value
  if (edited === '' || (props.desktop && edited === loadedRemaining.value)) return undefined
  return edited
})
const notice = computed(() => {
  if (feedback.value !== '已保存') return feedback.value
  const saved = settings.current.value?.value
  const matchesSaved = saved && draft.monthly_yuan !== '' && Number(draft.monthly_yuan) === Number(saved.monthly_yuan)
    && draft.reset_day === saved.reset_day && normalizeResetTime(draft.reset_time) === normalizeResetTime(saved.reset_time)
    && editedRemaining.value === undefined
  return matchesSaved ? feedback.value : ''
})

const preview = computed(() => {
  const resetDay = draft.reset_day
  const time = normalizeResetTime(draft.reset_time)
  if (!Number.isInteger(resetDay) || resetDay < 1 || resetDay > 31 || !time) return '—'
  const savedCycle = cycle.value
  if (savedCycle?.end && savedCycle.reset_day === resetDay && normalizeResetTime(savedCycle.reset_time) === time) {
    return timeLabel(savedCycle.end)
  }
  const value = now.value
  if (!/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(value)) return '—'
  const [year, month] = value.slice(0, 7).split('-').map(Number)
  const boundary = (targetYear: number, targetMonth: number) => {
    const day = Math.min(resetDay, new Date(Date.UTC(targetYear, targetMonth, 0)).getUTCDate())
    return [targetYear, pad(targetMonth), pad(day)].join('-') + ' ' + time
  }
  const thisMonth = boundary(year, month)
  return thisMonth > value ? thisMonth : boundary(year + Number(month === 12), month % 12 + 1)
})

async function load() {
  const value = await settings.load()
  if (value) {
    Object.assign(draft, { monthly_yuan: value.monthly_yuan, reset_day: value.reset_day, reset_time: normalizeResetTime(value.reset_time) })
  }
  await readCycle()
}

async function readCycle() {
  const summary = await api.request<{
    cycle?: Cycle
    now?: string
    remaining_yuan?: number | string
    gateway?: { server_time?: number }
  }>('/admin/summary').catch(() => undefined)
  if (!summary) return
  cycle.value = summary.cycle
  currentRemaining.value = summary.remaining_yuan
  if (summary.now) {
    now.value = timeLabel(summary.now)
  } else if (summary.gateway?.server_time != null) {
    // The desktop webview and its local backend use the same system time zone.
    const date = new Date(summary.gateway.server_time * 1000)
    const localDate = [date.getFullYear(), pad(date.getMonth() + 1), pad(date.getDate())].join('-')
    const localTime = [date.getHours(), date.getMinutes(), date.getSeconds()].map(pad).join(':')
    now.value = localDate + ' ' + localTime
  }
}

async function save() {
  const edited = editedRemaining.value
  const value = { ...draft, remaining_yuan: remainingToSave.value }
  if (await settings.save(value)) {
    if (props.desktop && value.remaining_yuan !== undefined) currentRemaining.value = value.remaining_yuan
    if (editedRemaining.value === edited) editedRemaining.value = undefined
    emit('saved')
    await readCycle()
  }
}
onMounted(load)
</script>

<template>
  <section id="budget" class="panel">
    <form :id="props.onboardingForm" class="form-stack" @submit.prevent="save">
      <h2 v-if="!props.onboardingForm">预算与周期</h2>
      <div class="form-grid">
        <label>月额度（元）<input v-model.number="draft.monthly_yuan" type="number" min="0" step="any" required /></label>
        <label v-if="!props.onboardingForm">
          {{ props.desktop ? '当前剩余额度（元）' : '调整当前剩余额度（元）' }}
          <input v-model.number="remaining" type="number" :min="props.desktop && remainingToSave === undefined ? undefined : 0" step="any" :aria-describedby="props.desktop ? undefined : 'budget-balance'" />
        </label>
        <label>重置日<input v-model.number="draft.reset_day" type="number" min="1" max="31" required /></label>
        <label>重置时刻<input v-model="draft.reset_time" type="time" step="1" required /></label>
      </div>
      <p v-if="!props.onboardingForm && !props.desktop" id="budget-balance">当前剩余额度 <strong class="mono">{{ money(currentRemaining) }}</strong>。修改调整金额并保存后，从该金额扣减新增用量，下个周期按月额度重置。</p>
      <p>下次重置 <strong class="mono">{{ preview }}</strong></p>
      <div v-if="!props.onboardingForm" class="actions"><button class="primary" :disabled="!canSave">保存预算</button></div>
      <SettingsNotice :feedback="notice" :conflict="conflict" :latest="latest" @reload="settings.refreshRevision()" />
    </form>
  </section>
</template>
