<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref } from 'vue'
import { adminClient, count, errorText, money, timeLabel } from './client'
import DayChart, { type Day } from './DayChart.vue'
import TrendChart, { type Trends } from './TrendChart.vue'
import type { Filters } from './requests'

defineProps<{ title: string }>()
const emit = defineEmits<{ requests: [filters: Partial<Filters>] }>()
interface Model { model: string; yuan: number | string; requests: number; input_tokens: number; output_tokens: number; cached_tokens: number }
interface Summary {
  cycle?: { start?: string; end?: string }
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
const updated = ref('')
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

async function refresh() {
  if (busy.value || document.hidden) return
  busy.value = true
  try {
    const [bill, trend] = await Promise.allSettled([api.request<Summary>('/admin/summary'), api.request<Trends>('/admin/trends')])
    if (bill.status === 'fulfilled') {
      summary.value = bill.value
      summaryError.value = ''
      updated.value = new Date().toLocaleTimeString('zh-CN')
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
  <div class="page-heading">
    <p v-if="summary?.cycle" class="subtitle mono">{{ timeLabel(summary.cycle.start) }} – {{ timeLabel(summary.cycle.end) }}</p>
    <div class="actions"><small v-if="updated">账单 {{ updated }} 更新</small></div>
  </div>
  <div class="dashboard-grid usage-dashboard">
    <div class="usage-column">
      <section class="bill">
        <div class="layer-stack" aria-hidden="true"><i></i><i></i><i></i><i></i></div>
        <h2>本周期账单消耗</h2>
        <div class="amount mono">{{ money(summary?.consumed_yuan) }}</div>
        <p v-if="summaryError" class="error" role="alert">{{ summaryError }}</p>
        <dl class="bill-facts">
          <div><dt>今日消耗</dt><dd>{{ money(trends?.today?.yuan) }}</dd></div>
          <div><dt>本周期请求</dt><dd>{{ count(summary?.request_count) }}</dd></div>
          <div><dt>峰时 / 谷时</dt><dd>{{ money(summary?.peak_yuan) }} / {{ money(summary?.offpeak_yuan) }}</dd></div>
        </dl>
        <div class="bill-balance"><span>本地剩余 <strong class="mono">{{ money(summary?.remaining_yuan) }}</strong></span><small>预算 {{ money(summary?.budget_yuan) }} · 剩余 {{ summary?.remaining_percent == null ? '—' : Number(summary.remaining_percent).toFixed(1) + '%' }}</small></div>
        <slot name="balance" />
      </section>
      <section class="panel daily-usage">
        <div class="section-head"><h2>每日消耗</h2><small v-if="summary?.all_time">历史累计 {{ money(summary.all_time.consumed_yuan) }} · {{ count(summary.all_time.request_count) }} 次</small></div>
        <DayChart :days="days" @select="day => emit('requests', { start_date: day, end_date: day })" />
      </section>
    </div>
    <div class="usage-column">
      <TrendChart :data="trends" :error="trendsError" />
      <section class="panel model-usage">
        <div class="section-head"><h2>模型用量</h2><small>成功请求</small></div>
        <div class="table-scroll"><table><thead><tr><th>上游模型</th><th>请求</th><th>输入 Token</th><th>输出 Token</th><th>缓存 Token</th><th>消耗</th></tr></thead><tbody>
          <tr v-for="model in summary?.by_model ?? []" :key="model.model"><td><button class="link-button mono" @click="emit('requests', { model: model.model })">{{ model.model }}</button></td><td>{{ count(model.requests) }}</td><td>{{ count(model.input_tokens) }}</td><td>{{ count(model.output_tokens) }}</td><td>{{ count(model.cached_tokens) }}</td><td>{{ money(model.yuan) }}</td></tr>
          <tr v-if="!summary?.by_model?.length"><td colspan="6" class="empty">暂无成功请求</td></tr>
        </tbody></table></div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.usage-dashboard { grid-template-areas: "bill trend" "daily daily" "models models"; }
.usage-column { display: contents; }
.bill { grid-area: bill; }
.trend { grid-area: trend; }
.daily-usage { grid-area: daily; }
.model-usage { grid-area: models; }

@media (max-width: 960px) {
  .usage-dashboard { grid-template-areas: "bill" "trend" "daily" "models"; }
}
</style>
