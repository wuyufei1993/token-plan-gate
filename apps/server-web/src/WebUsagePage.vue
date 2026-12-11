<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref, useId } from 'vue'
import { adminClient, count, errorText, money } from '@token-plan-gate/ui/client'
import DayChart, { type Day } from '@token-plan-gate/ui/DayChart.vue'
import TrendChart, { type Trends } from '@token-plan-gate/ui/TrendChart.vue'
import type { Filters } from '@token-plan-gate/ui/requests'
import WebIcon from './WebIcon.vue'

defineProps<{ title: string }>()
const emit = defineEmits<{ requests: [filters: Partial<Filters>] }>()

interface Model {
  model: string
  yuan: number | string
  requests: number
  input_tokens: number
  output_tokens: number
  cached_tokens: number
}
interface Summary {
  now?: string
  cycle?: { start?: string; end?: string; start_ts?: number; end_ts?: number }
  consumed_yuan?: number | string
  budget_yuan?: number | string
  remaining_yuan?: number | string
  remaining_percent?: number | string
  peak_yuan?: number | string
  offpeak_yuan?: number | string
  request_count?: number
  by_day?: Day[]
  by_model?: Model[]
  all_time?: { consumed_yuan: number | string; request_count: number }
}

const api = inject(adminClient)!
const summary = ref<Summary>()
const trends = ref<Trends>()
const summaryError = ref('')
const trendsError = ref('')
const busy = ref(false)
const cycleTimeId = useId()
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
  const filled = range.map(day => existing.get(day) ?? { day, yuan: 0, requests: 0 })
  for (const item of byDay) if (!range.includes(item.day)) filled.push(item)
  return filled.sort((left, right) => left.day.localeCompare(right.day))
})

const hasBudget = computed(() => Number(summary.value?.budget_yuan) > 0)
const remainingPercent = computed(() => Number(summary.value?.remaining_percent ?? 0))
const progressPercent = computed(() => hasBudget.value ? Math.min(100, Math.max(0, remainingPercent.value)) : 0)
const budgetLevel = computed(() => !hasBudget.value ? 'normal'
  : remainingPercent.value < 5 ? 'critical'
    : remainingPercent.value < 20 ? 'warning' : 'normal')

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
  return { percent: Math.min(100, seconds / (end - start) * 100), days: Math.ceil(seconds / 86400) }
})
const dailyAvailable = computed(() => {
  const remaining = summary.value?.remaining_yuan
  const left = cycleRemaining.value?.days
  if (remaining == null || !left) return undefined
  return Math.max(0, Number(remaining)) / left
})

const totalTokens = computed(() => (summary.value?.by_model ?? [])
  .reduce((sum, model) => sum + model.input_tokens + model.output_tokens + model.cached_tokens, 0))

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
  <div class="web-usage-page">
    <section class="budget-card" :class="`is-${budgetLevel}`" aria-labelledby="web-budget-title">
      <div class="budget-copy">
        <div class="budget-heading">
          <span id="web-budget-title" class="budget-label">本周期账单消耗</span>
          <span v-if="summary?.cycle" class="cycle-range">
            <time :datetime="summary.cycle.start">{{ dateText(summary.cycle.start, true) }}</time> —
            <time :datetime="inclusiveEnd(summary.cycle.end)">{{ dateText(inclusiveEnd(summary.cycle.end)) }}</time>
          </span>
        </div>
        <div class="budget-amount"><span v-if="summary?.consumed_yuan != null">¥</span>{{ summary?.consumed_yuan == null ? '—' : Number(summary.consumed_yuan).toFixed(2) }}</div>
        <p class="budget-facts">
          <span>今日消耗 <strong>{{ money(trends?.today?.yuan) }}</strong></span>
          <i aria-hidden="true" />
          <span>本周期请求 <strong>{{ count(summary?.request_count) }}</strong></span>
          <i aria-hidden="true" />
          <span>峰时 / 谷时 <strong>{{ money(summary?.peak_yuan) }} / {{ money(summary?.offpeak_yuan) }}</strong></span>
        </p>
      </div>
      <div class="budget-visual">
        <div class="budget-meta">
          <span>本地剩余</span>
          <strong>{{ money(summary?.remaining_yuan) }}</strong>
        </div>
        <div
          class="budget-track"
          role="progressbar"
          aria-label="本周期剩余预算"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-valuenow="progressPercent"
          :aria-describedby="cycleRemaining ? cycleTimeId : undefined"
        >
          <i :style="{ scale: `${progressPercent / 100} 1` }" />
          <span v-if="cycleRemaining" class="time-marker" aria-hidden="true" :style="{ insetInlineStart: `${cycleRemaining.percent}%` }" />
        </div>
        <div class="budget-foot">
          <span>预算 {{ money(summary?.budget_yuan) }} · 剩余 {{ summary?.remaining_percent == null ? '—' : Number(summary.remaining_percent).toFixed(1) + '%' }}</span>
          <span v-if="cycleRemaining" :id="cycleTimeId">周期剩余 {{ cycleRemaining.percent.toFixed(1) }}% · {{ cycleRemaining.days }} 天</span>
          <span class="budget-daily">日均可用 {{ money(dailyAvailable) }}</span>
        </div>
      </div>
    </section>
    <p v-if="summaryError" class="error" role="alert">{{ summaryError }}</p>

    <div class="metric-row">
      <section>
        <span class="metric-icon"><WebIcon name="zap" /></span>
        <div><small>今日消耗</small><strong>{{ money(trends?.today?.yuan) }}</strong></div>
        <em>今日</em>
      </section>
      <section>
        <span class="metric-icon"><WebIcon name="activity" /></span>
        <div><small>本周期请求</small><strong>{{ count(summary?.request_count) }}</strong></div>
        <em>当前周期</em>
      </section>
      <section>
        <span class="metric-icon"><WebIcon name="tokens" /></span>
        <div><small>总 Token</small><strong>{{ summary ? compact(totalTokens) : '—' }}</strong></div>
        <em>{{ summary?.by_model?.length ?? 0 }} 个模型</em>
      </section>
    </div>

    <TrendChart class="token-trend" :data="trends" :error="trendsError" full-width />

    <section class="panel daily-usage" aria-labelledby="web-daily-title">
      <div class="usage-panel-head">
        <div>
          <h2 id="web-daily-title">每日消耗</h2>
          <p v-if="summary?.all_time">历史累计 {{ money(summary.all_time.consumed_yuan) }} · {{ count(summary.all_time.request_count) }} 次</p>
        </div>
      </div>
      <DayChart :days="days" @select="day => emit('requests', { start_date: day, end_date: day })" />
    </section>

    <section class="panel model-usage" aria-labelledby="web-models-title">
      <div class="usage-panel-head">
        <div>
          <h2 id="web-models-title">模型用量</h2>
          <p>成功请求</p>
        </div>
        <WebIcon name="models" />
      </div>
      <div class="table-scroll" role="region" aria-labelledby="web-models-title" tabindex="0">
        <table>
          <thead><tr><th>上游模型</th><th>请求</th><th>输入 Token</th><th>输出 Token</th><th>缓存 Token</th><th>消耗</th></tr></thead>
          <tbody>
            <tr v-for="model in summary?.by_model ?? []" :key="model.model">
              <td><button type="button" class="link-button mono" @click="emit('requests', { model: model.model })">{{ model.model }}</button></td>
              <td>{{ count(model.requests) }}</td>
              <td>{{ count(model.input_tokens) }}</td>
              <td>{{ count(model.output_tokens) }}</td>
              <td>{{ count(model.cached_tokens) }}</td>
              <td>{{ money(model.yuan) }}</td>
            </tr>
            <tr v-if="!summary?.by_model?.length"><td colspan="6" class="empty">暂无成功请求</td></tr>
          </tbody>
        </table>
      </div>
    </section>
  </div>
</template>

<style scoped>
.web-usage-page {
  container: usage / inline-size;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-auto-rows: min-content;
  gap: var(--web-gap);
}

.web-usage-page > * {
  min-inline-size: 0;
  margin-top: 0;
}

/*
 * 宽屏且视口够高时铺满一屏：底部两块等分剩余高度，模型表在内部滚动，整页不出滚动条。
 * 其余尺寸退回普通的纵向堆叠 + 页面滚动，避免小窗口里图表被压扁。
 */
@media (min-width: 1000px) and (min-height: 700px) {
  .web-usage-page {
    grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr);
    grid-template-rows: auto auto auto auto minmax(0, 1fr);
    block-size: 100%;
    min-block-size: 0;
  }

  .web-usage-page > .budget-card,
  .web-usage-page > .error,
  .web-usage-page > .metric-row,
  .web-usage-page > .token-trend {
    grid-column: 1 / -1;
  }

  /* 两块共用最后一行，行高由同一约束决定，因此天然等高 */
  .web-usage-page > .daily-usage,
  .web-usage-page > .model-usage {
    grid-row: 5;
    min-block-size: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  /*
   * 底部两块必须留出可用的最小高度（标题 + 若干行数据），
   * 否则在 768px 高的笔记本屏上会被上层内容压到只剩一条缝。
   * 让趋势图所在行承担剩余空间的收缩。
   */
  .web-usage-page > .daily-usage,
  .web-usage-page > .model-usage {
    min-block-size: clamp(132px, 20vh, 320px);
  }

  .web-usage-page > .daily-usage { grid-column: 1; }
  .web-usage-page > .model-usage { grid-column: 2; }

  /* 矮视口（≤860px 高）把各处留白再收一档，把空间让给底部列表 */
  .web-usage-page { gap: clamp(8px, 1.2vh, 14px); }

  .usage-panel-head {
    margin-block-end: 10px;
  }

  .budget-card {
    padding-block: clamp(12px, 1.6vh, 20px);
  }

  .token-trend {
    padding-block: clamp(10px, 1.4vh, 16px);
  }

  /*
   * 趋势图高度现在由容器决定（组件按真实宽高生成 viewBox，绘制区铺满整行）。
   * 矮视口只需要把 --chart-height 收一点，图表随之等比压缩，不会再横向留白。
   */
  .token-trend {
    --chart-height: clamp(176px, 22vh, 235px);
  }
}

.range-dash {
  margin-inline: 6px;
  color: var(--muted);
}

/* ---------- 预算卡 ---------- */

.budget-card {
  --budget-tone: var(--brand);
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  align-items: center;
  gap: clamp(20px, 4vw, 48px);
  padding: clamp(14px, 2vh, 22px) clamp(16px, 2.4vw, 26px);
  border: 1px solid color-mix(in srgb, var(--brand) 18%, var(--line));
  border-radius: var(--web-radius);
  background: linear-gradient(135deg, var(--hero), var(--hero-end));
  color: var(--hero-text);
  box-shadow: var(--web-shadow);
  overflow: hidden;
}

.budget-card.is-warning { --budget-tone: #c2410c; }
.budget-card.is-critical { --budget-tone: var(--error); }

:global(:root[data-theme='dark']) .budget-card.is-warning { --budget-tone: #fb923c; }
:global(:root[data-theme='dark']) .budget-card.is-critical { --budget-tone: #ff9aa3; }

.budget-heading {
  display: flex;
  align-items: center;
  gap: 11px;
  flex-wrap: wrap;
}

.budget-label {
  color: var(--hero-muted);
  font-size: 12px;
  font-weight: 550;
}

.cycle-range {
  padding-inline-start: 11px;
  border-inline-start: 1px solid color-mix(in srgb, var(--hero-muted) 32%, transparent);
  color: var(--hero-muted);
  font-size: 11px;
}

.budget-amount {
  margin-block: 4px 8px;
  font-family: var(--mono);
  font-size: clamp(28px, 3vw, 36px);
  font-weight: 700;
  letter-spacing: -.045em;
  line-height: 1.08;
}

.budget-amount > span {
  margin-inline-end: 3px;
  color: var(--brand);
  font-size: .55em;
  font-weight: 650;
}

.budget-facts {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 9px;
  color: var(--hero-muted);
  font-size: 11px;
  line-height: 1.6;
}

.budget-facts i {
  display: inline-block;
  block-size: 10px;
  border-inline-start: 1px solid color-mix(in srgb, var(--hero-muted) 32%, transparent);
}

.budget-facts strong {
  color: var(--hero-text);
  font-family: var(--mono);
  font-weight: 650;
}

.budget-meta {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  color: var(--hero-muted);
  font-size: 11px;
}

.budget-meta strong {
  color: var(--hero-text);
  font-family: var(--mono);
  font-size: 18px;
  font-weight: 650;
  letter-spacing: -.02em;
}

.budget-track {
  position: relative;
  block-size: 7px;
  margin-block: 12px 10px;
  border-radius: 20px;
  background: color-mix(in srgb, var(--hero-muted) 20%, transparent);
}

.budget-track i {
  display: block;
  inline-size: 100%;
  block-size: 100%;
  border-radius: inherit;
  background: var(--budget-tone);
  transform-origin: left;
  transition: scale 320ms ease, background-color 180ms ease;
}

.time-marker {
  position: absolute;
  inset-block-start: 50%;
  inline-size: 2px;
  block-size: 14px;
  border-radius: 2px;
  background: var(--hero-text);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--hero) 62%, transparent);
  translate: -50% -50%;
  transition: inset-inline-start 320ms ease;
}

.budget-foot {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 12px;
  color: var(--hero-muted);
  font-size: 11px;
}

.budget-daily { margin-inline-start: auto; }

/* ---------- 指标行 ---------- */

.metric-row {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--web-gap);
}

.metric-row section {
  display: flex;
  align-items: center;
  gap: 11px;
  min-inline-size: 0;
  padding: 10px 15px;
  border: 1px solid var(--web-edge);
  border-radius: 10px;
  background: var(--panel);
  box-shadow: var(--web-shadow);
}

.metric-icon {
  display: grid;
  place-items: center;
  flex: none;
  inline-size: 30px;
  block-size: 30px;
  border-radius: 8px;
  background: var(--hero);
  color: var(--brand);
}

.metric-row section > div {
  display: grid;
  gap: 3px;
  min-inline-size: 0;
}

.metric-row small {
  color: var(--muted);
  font-size: 11px;
}

.metric-row strong {
  font-family: var(--mono);
  font-size: 15px;
  font-weight: 650;
}

.metric-row em {
  margin-inline-start: auto;
  color: var(--muted);
  font-size: 10px;
  font-style: normal;
  white-space: nowrap;
}

/* ---------- 面板 ---------- */

.usage-panel-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-block-end: 14px;
}

.usage-panel-head h2 { font-size: 15px; }

.usage-panel-head p {
  margin-block-start: 4px;
  color: var(--muted);
  font-size: 11px;
}

.usage-panel-head > svg { color: var(--brand); flex: none; }

.token-trend :deep(.chart-content) { max-width: none; }

/*
 * 一屏模式下收紧整块面板的内边距与图例占位，把纵向空间让给底部面板。
 * 不要在这里改 .chart-content / svg 的高度：图表高度由 --chart-height 统一控制，
 * 直接压 SVG 会让它按 viewBox 等比内缩，两侧重新出现留白。
 */
@media (min-width: 1000px) and (min-height: 700px) {
  .token-trend :deep(.section-head) {
    margin-block-end: 6px;
  }

  .token-trend :deep(.chart-legend) {
    margin-block-end: 2px;
  }
}

.token-trend :deep(.trend-lines path) {
  stroke-width: 2px;
  vector-effect: non-scaling-stroke;
}

.token-trend :deep(.chart-legend) {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
  margin-block-end: 6px;
}

.token-trend :deep(.chart-series) { grid-column: 2; }

.token-trend :deep(.segmented) {
  gap: 2px;
  padding: 2px;
  border-radius: var(--web-radius-sm);
  background: var(--panel-alt);
}

.token-trend :deep(.segmented button) {
  min-block-size: 26px;
  padding: 3px 9px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--muted);
  font-size: 11px;
}

.token-trend :deep(.segmented button[aria-pressed='true']) {
  background: var(--panel);
  color: var(--text);
  font-weight: 650;
  box-shadow: 0 1px 3px color-mix(in srgb, var(--text) 10%, transparent);
}

.model-usage .table-scroll {
  /* 抵消卡片内边距，让表格左右贴齐边框 */
  margin-inline: calc(-1 * var(--web-pad-x));
  margin-block-end: calc(-1 * var(--web-pad-y));
  /* 表体滚动而不是整页滚动：占满卡片剩余高度后在此处内部滚动 */
  flex: 1 1 auto;
  min-block-size: 0;
  overflow: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  scrollbar-color: color-mix(in srgb, var(--muted) 58%, var(--line)) transparent;
}

@media (max-width: 999px), (max-height: 699px) {
  .model-usage .table-scroll { max-block-size: min(26rem, 60dvh); }
}

.model-usage .table-scroll:focus-visible { outline-offset: -2px; }

.model-usage .table-scroll::-webkit-scrollbar { width: 8px; height: 8px; }
.model-usage .table-scroll::-webkit-scrollbar-thumb {
  border: 2px solid transparent;
  border-radius: 999px;
  background: color-mix(in srgb, var(--muted) 58%, var(--line)) padding-box;
}
.model-usage .table-scroll::-webkit-scrollbar-thumb:hover {
  background-color: var(--muted);
}

.model-usage table {
  width: max-content;
  min-width: 100%;
  border-collapse: collapse;
  white-space: nowrap;
}

/* 表头在卡片内吸顶，滚动长列表时列名始终可见 */
.model-usage thead th {
  position: sticky;
  top: 0;
  z-index: 1;
  border-block-start: 1px solid var(--web-edge);
  border-block-end: 1px solid var(--web-edge);
}

.model-usage td,
.model-usage th {
  padding-inline: var(--web-pad-x);
}

.model-usage td:last-child,
.model-usage th:last-child { text-align: right; }

.model-usage td.empty {
  text-align: center;
  padding-block: 22px;
}

.daily-usage {
  align-self: stretch;
}

.daily-usage :deep(.chart-content) {
  /* 基座给 .chart-content 设了 max-width: calc(235px * aspect)，这里要压过它，
     否则图表会保持窄幅居中、在宽卡片里留出大片空白 */
  max-width: none;
  width: 100%;
  /* 图表吃掉卡片剩余高度，与右侧模型表格等高 */
  flex: 1 1 auto;
  min-block-size: 0;
}

/*
 * DayChart 的 SVG 带 viewBox 且默认 preserveAspectRatio="xMidYMid meet"：
 * 让元素盒子填满容器、由 SVG 自己按比例内缩并居中。
 * 若只给 width:100%，高度会按宽度算出来，在矮卡片里就会溢出被裁掉。
 */
.daily-usage :deep(.chart-content svg) {
  display: block;
  width: 100%;
  height: 100%;
}

@media (prefers-reduced-motion: no-preference) {
  .web-usage-page { animation: usage-enter 160ms ease-out; }
  .budget-track i { animation: usage-grow 620ms ease-out both; }
}

@keyframes usage-enter { from { opacity: 0; translate: 0 5px; } }
@keyframes usage-grow { from { scale: 0 1; } }

@container usage (max-width: 760px) {
  .budget-card {
    grid-template-columns: 1fr;
    gap: 20px;
  }
}

@container usage (max-width: 560px) {
  .metric-row { grid-template-columns: 1fr; }
  .budget-daily { margin-inline-start: 0; }
  .token-trend :deep(.chart-legend) {
    grid-template-columns: 1fr;
    justify-items: start;
  }
  .token-trend :deep(.chart-series) { grid-column: 1; }
}
</style>
