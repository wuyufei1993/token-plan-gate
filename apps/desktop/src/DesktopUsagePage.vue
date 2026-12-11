<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref, useId } from 'vue'
import { adminClient, count, errorText, money } from '@token-plan-gate/ui/client'
import DayChart, { type Day } from '@token-plan-gate/ui/DayChart.vue'
import TrendChart, { type Trends } from '@token-plan-gate/ui/TrendChart.vue'
import type { Filters } from '@token-plan-gate/ui/requests'
import DesktopIcon from './DesktopIcon.vue'

interface Model { model: string; yuan: number | string; requests: number; input_tokens: number; output_tokens: number; cached_tokens: number }
interface Summary {
  now?: string
  cycle?: { start?: string; end?: string; start_ts?: number; end_ts?: number }
  budget_yuan?: number | string
  remaining_yuan?: number | string
  remaining_percent?: number | string
  request_count?: number
  by_day?: Day[]
  by_model?: Model[]
}

const emit = defineEmits<{ requests: [filters: Partial<Filters>] }>()
const api = inject(adminClient)!
const summary = ref<Summary>()
const trends = ref<Trends>()
const summaryError = ref('')
const trendsError = ref('')
const metric = ref<'amount' | 'requests'>('amount')
const cycleTimeId = useId()
const busy = ref(false)
let timer: number | undefined

function cycleDays(start: string, end: string) {
  const first = start.slice(0, 10)
  const last = end.slice(0, 10)
  if (first > last) return []
  const endsAtMidnight = end.length <= 10 || end.slice(11, 19) === '00:00:00'
  const days: string[] = []
  const cursor = new Date(first + 'T00:00:00Z')
  const limit = new Date(last + 'T00:00:00Z')
  while (cursor <= limit) {
    if (!endsAtMidnight || cursor < limit) days.push(cursor.toISOString().slice(0, 10))
    cursor.setUTCDate(cursor.getUTCDate() + 1)
  }
  return days
}
const days = computed<Day[]>(() => {
  const cycle = summary.value?.cycle
  const byDay = summary.value?.by_day ?? []
  if (!cycle?.start || !cycle?.end) return byDay
  const range = cycleDays(cycle.start, cycle.end)
  if (!range.length) return byDay
  const existing = new Map(byDay.map(item => [item.day, item]))
  return range.map(day => existing.get(day) ?? { day, yuan: 0, requests: 0 })
})
const nowSeconds = computed(() => {
  if (!summary.value?.now) return Date.now() / 1000
  const parsed = new Date(summary.value.now.replace(' ', 'T')).getTime()
  return Number.isFinite(parsed) ? parsed / 1000 : Date.now() / 1000
})
const cycleRemaining = computed(() => {
  const start = summary.value?.cycle?.start_ts
  const end = summary.value?.cycle?.end_ts
  if (start == null || end == null || end <= start) return undefined
  const seconds = Math.max(0, end - nowSeconds.value)
  return {
    percent: Math.min(100, seconds / (end - start) * 100),
    days: Math.ceil(seconds / 86400),
  }
})
const hasBudget = computed(() => Number(summary.value?.budget_yuan) > 0)
const remainingPercent = computed(() => Number(summary.value?.remaining_percent ?? 0))
const progressPercent = computed(() => hasBudget.value ? Math.min(100, Math.max(0, remainingPercent.value)) : 0)
const budgetLevel = computed(() => !hasBudget.value ? 'normal' : remainingPercent.value < 5 ? 'critical' : remainingPercent.value < 20 ? 'warning' : 'normal')
const usedBudget = computed(() => {
  const budget = summary.value?.budget_yuan
  const remaining = summary.value?.remaining_yuan
  if (budget == null || remaining == null) return undefined
  return Number(budget) - Number(remaining)
})
const dailyAvailable = computed(() => {
  const remaining = summary.value?.remaining_yuan
  const days = cycleRemaining.value?.days
  if (remaining == null || !days) return undefined
  return Math.max(0, Number(remaining)) / days
})
const totalTokens = computed(() => (summary.value?.by_model ?? [])
  .reduce((sum, model) => sum + model.input_tokens + model.output_tokens + model.cached_tokens, 0))
const modelTotal = computed(() => (summary.value?.by_model ?? []).reduce((sum, model) => sum + Number(model.yuan), 0))

function compact(value: number) {
  return Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 2 }).format(value)
}
function dateText(value: string | undefined, includeYear = false) {
  if (!value) return ''
  const [year, month, day] = value.slice(0, 10).split('-').map(Number)
  if (!year || !month || !day) return ''
  return `${includeYear ? `${year}年` : ''}${month}月${day}日`
}
function inclusiveEnd(value: string | undefined) {
  if (!value) return undefined
  const endsAtMidnight = value.length <= 10 || value.slice(11, 19) === '00:00:00'
  if (!endsAtMidnight) return value
  const date = new Date(value.slice(0, 10) + 'T00:00:00Z')
  date.setUTCDate(date.getUTCDate() - 1)
  return date.toISOString().slice(0, 10)
}
function modelShare(model: Model) {
  return modelTotal.value > 0 ? Number(model.yuan) / modelTotal.value * 100 : 0
}
function modelTokens(model: Model) {
  return compact(model.input_tokens + model.output_tokens + model.cached_tokens)
}
async function refresh() {
  if (busy.value || document.hidden) return
  busy.value = true
  try {
    const [bill, trend] = await Promise.allSettled([api.request<Summary>('/admin/summary'), api.request<Trends>('/admin/trends')])
    if (bill.status === 'fulfilled') {
      summary.value = bill.value
      summaryError.value = ''
    } else summaryError.value = errorText(bill.reason)
    if (trend.status === 'fulfilled') {
      trends.value = trend.value
      trendsError.value = ''
    } else trendsError.value = errorText(trend.reason)
  } finally {
    busy.value = false
  }
}
function visibility() { if (!document.hidden) void refresh() }
onMounted(() => {
  void refresh()
  timer = window.setInterval(refresh, 30_000)
  document.addEventListener('visibilitychange', visibility)
})
onBeforeUnmount(() => {
  window.clearInterval(timer)
  document.removeEventListener('visibilitychange', visibility)
})
</script>

<template>
  <div class="desktop-usage-page">
    <section class="budget-card" :class="`is-${budgetLevel}`" aria-labelledby="desktop-budget-title">
      <div class="budget-copy">
        <div class="budget-heading">
          <span class="budget-label" id="desktop-budget-title">本周期已用额度</span>
          <span v-if="summary?.cycle" class="cycle-range"><time :datetime="summary.cycle.start">{{ dateText(summary.cycle.start, true) }}</time> — <time :datetime="inclusiveEnd(summary.cycle.end)">{{ dateText(inclusiveEnd(summary.cycle.end)) }}</time></span>
        </div>
        <div class="budget-amount"><span v-if="usedBudget != null">¥</span>{{ usedBudget?.toFixed(2) ?? '—' }}</div>
        <p>预算 {{ money(summary?.budget_yuan) }} <i /> 剩余 <strong>{{ money(summary?.remaining_yuan) }}</strong></p>
      </div>
      <div class="budget-visual">
        <div class="budget-meta"><span>剩余额度</span><strong>{{ hasBudget ? remainingPercent.toFixed(1) + '%' : '未设置' }}</strong></div>
        <div class="budget-track" role="progressbar" aria-label="本周期剩余额度" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="progressPercent" :aria-describedby="cycleRemaining ? cycleTimeId : undefined">
          <i :style="{ scale: `${progressPercent / 100} 1` }" />
          <span v-if="cycleRemaining" class="time-marker" aria-hidden="true" :style="{ insetInlineStart: `${cycleRemaining.percent}%` }" />
        </div>
        <div class="budget-foot">
          <span v-if="cycleRemaining" :id="cycleTimeId">周期剩余 {{ cycleRemaining.percent.toFixed(1) }}% · {{ cycleRemaining.days }} 天</span>
          <span class="budget-daily">日均可用 {{ money(dailyAvailable) }}</span>
        </div>
      </div>
    </section>
    <p v-if="summaryError" class="error" role="alert">{{ summaryError }}</p>

    <div class="metric-row">
      <section><span class="metric-icon"><DesktopIcon name="zap" :size="17" /></span><div><small>今日消耗</small><strong>{{ money(trends?.today?.yuan) }}</strong></div><em>今日</em></section>
      <section><span class="metric-icon"><DesktopIcon name="activity" :size="17" /></span><div><small>本周期请求</small><strong>{{ count(summary?.request_count) }}</strong></div><em>当前周期</em></section>
      <section><span class="metric-icon"><DesktopIcon name="models" :size="17" /></span><div><small>总 Token</small><strong>{{ summary ? compact(totalTokens) : '—' }}</strong></div><em>{{ summary?.by_model?.length ?? 0 }} 个模型</em></section>
    </div>

    <TrendChart class="token-trend" :data="trends" :error="trendsError" full-width />

    <div class="usage-grid">
      <section class="panel chart-panel" aria-labelledby="desktop-daily-title">
        <div class="usage-panel-head">
          <div><h2 id="desktop-daily-title">消耗趋势</h2><p>本周期每日数据</p></div>
          <div class="usage-segment" role="group" aria-label="图表指标"><button type="button" :aria-pressed="metric === 'amount'" @click="metric = 'amount'">费用</button><button type="button" :aria-pressed="metric === 'requests'" @click="metric = 'requests'">请求</button></div>
        </div>
        <DayChart :days="days" :metric="metric" @select="day => emit('requests', { start_date: day, end_date: day })" />
      </section>

      <section class="panel models-panel" aria-labelledby="desktop-models-title">
        <div class="usage-panel-head"><div><h2 id="desktop-models-title">模型用量</h2><p>按本周期消耗排序</p></div><DesktopIcon name="models" :size="17" /></div>
        <ol v-if="summary?.by_model?.length" class="model-list">
          <li v-for="(model, index) in summary.by_model" :key="model.model">
            <button type="button" class="model-row" :aria-label="`查看 ${model.model} 的活动记录`" @click="emit('requests', { model: model.model })">
              <span class="model-rank">{{ index + 1 }}</span>
              <span class="model-info"><span class="model-name"><strong>{{ model.model }}</strong><span>{{ count(model.requests) }} 次 · {{ modelTokens(model) }}</span></span><span class="model-progress"><i :style="{ scale: `${modelShare(model) / 100} 1` }" /></span></span>
              <strong class="model-amount">{{ money(model.yuan) }}</strong>
            </button>
          </li>
        </ol>
        <p v-else class="empty">暂无成功请求</p>
      </section>
    </div>
  </div>
</template>

<style scoped>
.desktop-usage-page { inline-size: 100%; container: usage / inline-size; }
.budget-card { --budget-tone: var(--brand); display: grid; grid-template-columns: 1fr 1fr; align-items: center; gap: 54px; padding: 25px 28px; border: 1px solid color-mix(in srgb, var(--brand) 18%, var(--line)); border-radius: var(--radius); background: linear-gradient(135deg, var(--hero), var(--hero-end)); color: var(--hero-text); }
.budget-card.is-warning { --budget-tone: #c2410c; }
.budget-card.is-critical { --budget-tone: var(--error); }
:global(:root[data-theme='dark']) .budget-card.is-warning { --budget-tone: #fb923c; }
.budget-heading { display: flex; align-items: center; gap: 11px; flex-wrap: wrap; }
.budget-label { color: var(--hero-muted); font-size: 11px; }
.cycle-range { padding-inline-start: 11px; border-inline-start: 1px solid color-mix(in srgb, var(--hero-muted) 35%, transparent); color: var(--hero-muted); font-size: 10px; }
.budget-amount { margin-block: 5px 8px; font-family: var(--mono); font-size: 38px; font-weight: 700; letter-spacing: -.05em; }
.budget-amount > span { margin-inline-end: 4px; color: var(--brand); font-size: 21px; }
.budget-copy p { color: var(--hero-muted); font-size: 10px; }
.budget-copy p i { display: inline-block; block-size: 9px; margin-inline: 8px; border-inline-start: 1px solid color-mix(in srgb, var(--hero-muted) 35%, transparent); vertical-align: -1px; }
.budget-copy p strong { color: var(--hero-text); font-weight: 600; }
.budget-meta { display: flex; align-items: center; justify-content: space-between; color: var(--hero-muted); font-size: 11px; }
.budget-meta strong { color: var(--budget-tone); font-family: var(--mono); font-size: 17px; }
.budget-track { position: relative; block-size: 7px; margin-block: 13px 10px; border-radius: 20px; background: color-mix(in srgb, var(--hero-muted) 18%, transparent); }
.budget-track i { display: block; inline-size: 100%; block-size: 100%; border-radius: inherit; background: var(--budget-tone); transform-origin: left; transition: scale 300ms ease, background-color 180ms ease; }
.time-marker { position: absolute; inset-block-start: 50%; inline-size: 2px; block-size: 15px; border-radius: 2px; background: var(--hero-text); box-shadow: 0 0 0 2px color-mix(in srgb, var(--hero) 65%, transparent); translate: -50% -50%; transition: inset-inline-start 300ms ease; }
.budget-foot { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; color: var(--hero-muted); font-size: 10px; }
.budget-daily { margin-inline-start: auto; }
.metric-row { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; margin-block-start: 14px; }
.metric-row section { display: flex; align-items: center; gap: 11px; min-inline-size: 0; padding: 13px 16px; border: 1px solid var(--line); border-radius: 10px; background: var(--panel); }
.metric-icon { display: grid; place-items: center; flex: none; inline-size: 32px; block-size: 32px; border-radius: 8px; background: var(--hero); color: var(--brand); }
.metric-row section > div { display: grid; gap: 3px; }
.metric-row small { color: var(--muted); font-size: 10px; }
.metric-row strong { font-family: var(--mono); font-size: 15px; font-weight: 650; }
.metric-row em { margin-inline-start: auto; color: var(--muted); font-size: 9px; font-style: normal; white-space: nowrap; }
/*
 * TrendChart 在 fullWidth 模式下按容器真实宽高绘制，高度取自 --chart-height。
 * 不设这个变量时高度恒为 235px，窗口拉宽后曲线会被压扁，所以这里按视口高度给一档范围。
 */
.token-trend { margin-block-start: 14px; --chart-height: clamp(200px, 30vh, 320px); }
.token-trend :deep(.chart-legend) {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
}
.token-trend :deep(.chart-series) { grid-column: 2; }
.token-trend :deep(.chart-content) { max-width: none; }
.token-trend :deep(.trend-lines path) {
  stroke-width: 2px;
  vector-effect: non-scaling-stroke;
}
.desktop-usage-page :deep(.chart-tooltip),
.token-trend :deep(.chart-empty) {
  font-size: var(--desktop-note-size);
  line-height: 1.45;
}
.desktop-usage-page :deep(.chart-tooltip strong) { font-weight: 650; }
.usage-grid { display: grid; grid-template-columns: minmax(0, 1.25fr) minmax(290px, .9fr); gap: 14px; margin-block-start: 14px; }
.chart-panel, .models-panel { min-inline-size: 0; }
.usage-panel-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; margin-block-end: 16px; }
.usage-panel-head h2 { font-size: 15px; }
.usage-panel-head p { margin-block-start: 5px; color: var(--muted); font-size: 11px; }
.usage-panel-head > svg { color: var(--brand); }
.usage-segment,
.token-trend :deep(.segmented) {
  display: inline-flex;
  gap: 2px;
  padding: 2px;
  border-radius: 6px;
  background: var(--panel-alt);
}
.usage-segment button,
.token-trend :deep(.segmented button) {
  min-block-size: 26px;
  padding: 3px 9px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--muted);
  font-size: var(--desktop-note-size);
}
.usage-segment button[aria-pressed='true'],
.token-trend :deep(.segmented button[aria-pressed='true']) {
  background: var(--panel);
  color: var(--text);
  font-weight: 650;
  box-shadow: 0 1px 3px color-mix(in srgb, var(--text) 8%, transparent);
}
.model-list { display: grid; gap: 8px; margin: 0; padding: 0; list-style: none; }
.model-row { display: flex; align-items: center; gap: 10px; inline-size: 100%; min-inline-size: 0; padding: 5px 0; border: 0; border-radius: 6px; background: transparent; text-align: left; }
.model-row:hover { background: var(--panel-alt); }
.model-rank { display: grid; place-items: center; flex: none; inline-size: 21px; block-size: 21px; border-radius: 5px; background: var(--panel-alt); color: var(--muted); font-family: var(--mono); font-size: 9px; }
.model-info { min-inline-size: 0; flex: 1; }
.model-name { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.model-name strong { min-inline-size: 0; font-family: var(--mono); font-size: 10px; font-weight: 600; overflow-wrap: anywhere; }
.model-name span { color: var(--muted); font-size: 8px; white-space: nowrap; }
.model-progress { display: block; block-size: 3px; margin-block-start: 8px; border-radius: 10px; background: var(--panel-alt); }
.model-progress i { display: block; inline-size: 100%; block-size: 100%; border-radius: inherit; background: color-mix(in srgb, var(--brand) 65%, var(--panel)); transform-origin: left; }
.model-amount { min-inline-size: 50px; text-align: right; font-family: var(--mono); font-size: 10px; font-weight: 600; }
.error { margin-block-start: 12px; }
@container usage (max-width: 700px) {
  .usage-grid { grid-template-columns: 1fr; }
  .budget-card { gap: 24px; }
}
@container usage (max-width: 560px) {
  .budget-card { grid-template-columns: 1fr; }
  .metric-row { grid-template-columns: 1fr; }
}
@media (prefers-reduced-motion: no-preference) {
  .desktop-usage-page { animation: usage-enter 160ms ease-out; }
  .budget-track i, .model-progress i { animation: usage-grow 550ms ease-out both; }
}
@keyframes usage-enter { from { opacity: 0; translate: 0 5px; } }
@keyframes usage-grow { from { scale: 0 1; } }
</style>
