<script setup lang="ts">
import { computed, inject, nextTick, ref, useId } from 'vue'
import { adminClient, errorText } from './client'
import type { Filters } from './requests'

const props = defineProps<{ start: string; end: string }>()
const emit = defineEmits<{ change: [range: Pick<Filters, 'start_date' | 'end_date'>] }>()
const id = useId()
const api = inject(adminClient)!
const dialog = ref<HTMLDialogElement>()
const trigger = ref<HTMLButtonElement>()
const opening = ref(false)
const clockError = ref('')
const start = ref('')
const end = ref('')
const pickingEnd = ref(false)
const hoveredDay = ref('')
const today = ref('')
const focusedDay = ref('')
const weekdays = ['一', '二', '三', '四', '五', '六', '日']
const dayLabel = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'full', timeZone: 'UTC' })
const monthLabel = new Intl.DateTimeFormat('zh-CN', { year: 'numeric', month: 'long', timeZone: 'UTC' })

// Use UTC for calendar arithmetic while keeping filter values as wall dates.
function asDate(day: string) {
  return new Date(day + 'T00:00:00Z')
}

function dayValue(date: Date) {
  return date.toISOString().slice(0, 10)
}

function supported(date: Date) {
  const year = date.getUTCFullYear()
  return year >= 1 && year <= 9999
}

const month = computed(() => asDate(focusedDay.value.slice(0, 7) + '-01'))
const days = computed(() => {
  const last = new Date(month.value)
  last.setUTCMonth(last.getUTCMonth() + 1, 0)
  return Array.from({ length: last.getUTCDate() }, (_, index) => {
    const date = new Date(month.value)
    date.setUTCDate(index + 1)
    return { number: index + 1, value: dayValue(date), label: dayLabel.format(date) }
  })
})
const leadingDays = computed(() => (month.value.getUTCDay() + 6) % 7)
const dateError = computed(() => !!start.value && !!end.value && start.value > end.value)
const highlighted = computed(() => pickingEnd.value && hoveredDay.value
  ? [start.value, hoveredDay.value].sort()
  : [start.value, end.value])
const valueLabel = computed(() => {
  if (props.start && props.end) return props.start === props.end ? props.start : `${props.start} ~ ${props.end}`
  if (props.start) return `自 ${props.start} 起`
  if (props.end) return `截至 ${props.end}`
  return '不限日期'
})

function focusDay() {
  dialog.value?.querySelector<HTMLButtonElement>(`[data-day="${focusedDay.value}"]`)?.focus()
}

async function open() {
  opening.value = true
  clockError.value = ''
  try {
    const { now } = await api.request<{ now: string }>('/admin/clock')
    today.value = now.slice(0, 10)
  } catch (error) {
    clockError.value = errorText(error)
    return
  } finally {
    opening.value = false
  }
  start.value = props.start
  end.value = props.end
  const initial = [props.start, props.end].map(asDate).find(supported)
  focusedDay.value = initial ? dayValue(initial) : today.value
  pickingEnd.value = false
  hoveredDay.value = ''
  await nextTick()
  dialog.value?.showModal()
  focusDay()
}

function moveMonth(offset: number) {
  const date = new Date(month.value)
  date.setUTCMonth(date.getUTCMonth() + offset)
  if (supported(date)) focusedDay.value = dayValue(date)
}

async function moveDay(event: KeyboardEvent) {
  const offset = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[event.key]
  if (offset === undefined) return
  event.preventDefault()
  const date = asDate(focusedDay.value)
  date.setUTCDate(date.getUTCDate() + offset)
  if (!supported(date)) return
  focusedDay.value = dayValue(date)
  await nextTick()
  focusDay()
}

function choose(day: string) {
  focusedDay.value = day
  if (!pickingEnd.value) {
    start.value = day
    end.value = day
    pickingEnd.value = true
    return
  }
  const [first, last] = [start.value, day].sort()
  applyRange(first, last)
}

function edit(value: string) {
  pickingEnd.value = false
  if (supported(asDate(value))) focusedDay.value = value
  if (!dateError.value) emit('change', { start_date: start.value, end_date: end.value })
}

function applyRange(first: string, last: string) {
  emit('change', { start_date: first, end_date: last })
  dialog.value?.close()
}

function clear() {
  emit('change', { start_date: '', end_date: '' })
  trigger.value?.focus()
}
</script>

<template>
  <div class="date-range">
    <span :id="id + '-label'">日期区间</span>
    <div class="range-control">
      <button ref="trigger" type="button" class="range-trigger" aria-haspopup="dialog"
        :aria-labelledby="id + '-label ' + id + '-value'" :aria-busy="opening" :disabled="opening" @click="open">
        <i class="calendar-icon" aria-hidden="true"></i>
        <span :id="id + '-value'" :class="{ muted: !props.start && !props.end }">{{ valueLabel }}</span>
      </button>
      <button v-if="props.start || props.end" type="button" class="range-clear" aria-label="清除日期区间" @click="clear">×</button>
    </div>
    <small v-if="clockError" class="error" role="alert">无法读取系统日期：{{ clockError }}</small>
    <Teleport to="body">
      <dialog ref="dialog" class="date-picker" :aria-labelledby="id + '-title'" @click.self="dialog?.close()">
        <div v-if="today" class="picker-form">
          <h2 :id="id + '-title'">选择日期区间</h2>
          <div class="range-inputs">
            <label>开始日期<input v-model="start" type="date" min="0001-01-01" max="9999-12-31" @change="edit(start)" /></label>
            <label>结束日期<input v-model="end" type="date" min="0001-01-01" max="9999-12-31" @change="edit(end)" /></label>
          </div>
          <p v-if="dateError" class="error" role="alert">开始日期不能晚于结束日期</p>
          <div class="calendar-header">
            <button type="button" aria-label="上个月" :disabled="focusedDay.startsWith('0001-01')" @click="moveMonth(-1)">‹</button>
            <strong aria-live="polite">{{ monthLabel.format(month) }}</strong>
            <button type="button" aria-label="下个月" :disabled="focusedDay.startsWith('9999-12')" @click="moveMonth(1)">›</button>
          </div>
          <div class="calendar-days" role="group" aria-label="日历" @keydown="moveDay" @pointerleave="hoveredDay = ''">
            <span v-for="weekday in weekdays" :key="weekday" class="weekday" aria-hidden="true">{{ weekday }}</span>
            <span v-for="blank in leadingDays" :key="blank" aria-hidden="true"></span>
            <button v-for="day in days" :key="day.value" type="button" class="calendar-day"
              :data-day="day.value" :aria-label="day.label" :tabindex="focusedDay === day.value ? 0 : -1"
              :aria-current="day.value === today ? 'date' : undefined"
              :aria-pressed="day.value === start || day.value === end"
              :class="{ 'in-range': day.value > highlighted[0] && day.value < highlighted[1] }"
              @focus="focusedDay = day.value"
              @pointerenter="hoveredDay = day.value"
              @click="choose(day.value)">{{ day.number }}</button>
          </div>
          <small aria-live="polite">{{ pickingEnd ? '再选一天作为区间终点' : '点击一天开始选择' }}</small>
          <div class="picker-actions">
            <button type="button" class="bare" :disabled="!props.start && !props.end" @click="applyRange('', '')">清空日期</button>
            <button type="button" @click="applyRange(today, today)">今天</button>
            <button type="button" @click="dialog?.close()">关闭</button>
          </div>
        </div>
      </dialog>
    </Teleport>
  </div>
</template>

<style scoped>
.date-range { display: grid; flex: 1 0 250px; gap: 6px; min-width: 0; font-size: 13px; }
.range-control { display: flex; min-height: 38px; border: 1px solid var(--line); border-radius: 7px; background: var(--field); }
.range-control:hover { border-color: var(--brand); }
.range-control button { border: 0; background: transparent; }
.range-trigger { flex: 1; justify-content: flex-start; gap: 9px; padding-inline: 10px; font-variant-numeric: tabular-nums; }
.range-clear { flex: none; padding: 0; width: 36px; color: var(--muted); font-size: 20px; }
.range-clear:hover { color: var(--text); }
.calendar-icon { position: relative; flex: none; width: 14px; height: 13px; border: 1px solid currentColor; border-radius: 2px; color: var(--muted); }
.calendar-icon::before { content: ''; position: absolute; inset: 3px 0 auto; border-top: 1px solid; }
.calendar-icon::after { content: ''; position: absolute; inset: -3px 2px auto; height: 4px; border-inline: 1px solid; }
.date-picker { width: min(390px, calc(100% - 24px)); max-height: calc(100% - 24px); padding: 0; border: 1px solid var(--line); border-radius: var(--radius); background: var(--panel); color: var(--text); box-shadow: 0 14px 48px #0c14254d; }
.date-picker::backdrop { background: #0c14256b; }
.picker-form { display: grid; gap: 12px; padding: clamp(12px, 4vw, 20px); }
.range-inputs { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.range-inputs label { display: grid; gap: 6px; font-size: 13px; }
.calendar-header { display: flex; justify-content: space-between; align-items: center; }
.calendar-header button { width: 36px; font-size: 20px; line-height: 1; }
.calendar-days { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); row-gap: 3px; text-align: center; }
.weekday { padding-block: 3px; font-size: 12px; color: var(--muted); }
.calendar-day { min-height: 36px; padding: 0; border: 1px solid transparent; background: transparent; font-variant-numeric: tabular-nums; }
.calendar-day:focus-visible { outline-offset: -2px; }
.calendar-day[aria-current='date'] { color: var(--brand); font-weight: 650; }
.calendar-day.in-range { border-radius: 0; background: var(--hero); color: var(--hero-text); }
.calendar-day[aria-pressed='true'] { background: var(--brand); color: var(--brand-ink); font-weight: 650; }
.calendar-day[aria-pressed='true']:focus-visible { outline-color: var(--brand-ink); }
.picker-actions { display: flex; gap: 8px; justify-content: flex-end; padding-top: 10px; border-top: 1px solid var(--line); }
.picker-actions .bare { margin-right: auto; }
@media (max-width: 560px) { .date-range { flex-basis: 100%; } }
</style>
