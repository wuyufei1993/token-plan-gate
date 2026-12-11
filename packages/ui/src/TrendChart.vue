<script setup lang="ts">
import { computed, ref, useTemplateRef, watchEffect } from 'vue'
import { count } from './client'
import ChartTooltip from './ChartTooltip.vue'
import { chartHeight, chartPointerX, chartWidth } from './chart'

export interface Point {
  ts: number
  end_ts: number
  time?: string
  start_time?: string
  end_time?: string
  input: number
  output: number
  cached: number
  cache_hit_rate?: number | null
  partial?: boolean
}
export interface Trends {
  today?: { date: string; yuan: number | string; requests?: number }
  timezone?: string
  hours?: Point[]
  windows?: { '24'?: Point[]; '6'?: Point[]; '1'?: Point[] }
}

const props = defineProps<{ data?: Trends; error?: string; fullWidth?: boolean }>()
const chart = useTemplateRef<HTMLElement>('chart')
const width = ref(chartWidth)
const measured = ref<number>()
/*
 * 非 fullWidth 时沿用 610×177 的设计尺寸，由 CSS 等比缩放。
 * fullWidth 下整块面板占满内容区宽度，若仍用固定 viewBox，
 * SVG 会保持固有宽高比内缩居中，两侧必然留下空白。
 * 因此这里量出容器的真实宽高直接当作 viewBox，绘制区与面板 1:1 对齐。
 */
const height = computed(() => props.fullWidth ? measured.value ?? 235 : chartHeight)
watchEffect(onCleanup => {
  const element = chart.value
  if (!props.fullWidth || !element) {
    width.value = chartWidth
    measured.value = undefined
    return
  }
  const resize = () => {
    const box = element.getBoundingClientRect()
    // 面板被折叠/隐藏时尺寸为 0，保留上一次的测量值，避免 viewBox 归零。
    if (box.width < 1 || box.height < 1) return
    width.value = Math.round(box.width)
    measured.value = Math.round(box.height)
  }
  resize()
  const observer = new ResizeObserver(resize)
  observer.observe(element)
  onCleanup(() => observer.disconnect())
}, { flush: 'post' })

const span = ref<'24' | '6' | '1'>('24')
const selected = ref<number>()
const points = computed(() => span.value === '24' ? props.data?.hours ?? [] : props.data?.windows?.[span.value] ?? [])
const maximum = computed(() => Math.max(1, ...points.value.flatMap(point => [point.input, point.output])))
const cacheRate = computed(() => {
  const input = points.value.reduce((sum, point) => sum + point.input, 0)
  return input ? points.value.reduce((sum, point) => sum + Math.min(point.cached, point.input), 0) * 100 / input : 0
})
const hasData = computed(() => points.value.some(point => point.input || point.output))
const active = computed(() => selected.value == null ? undefined : points.value[selected.value])
const left = 52
const right = computed(() => width.value - left)
const bottom = computed(() => height.value - 24)
const top = 15
// 绘图区的最小可用宽度：容器极窄时右边界会缩到 left 之内，
// 这里统一兜底，避免 x() 与刻度估算各用各的跨度而互相错位。
const plot = computed(() => Math.max(120, right.value - left))

function x(index: number) { return left + plot.value * index / Math.max(1, points.value.length - 1) }
function y(ratio: number) { return bottom.value - (bottom.value - top) * ratio }
function hit(point: Point) { return point.input ? Math.min(point.input, point.cached) * 100 / point.input : 0 }
function percent(value: number) { return value.toFixed(1) + '%' }

// 分桶窗口已按整小时 / 整 15 分钟 / 整 5 分钟对齐，
// 这里只需把服务端给的标签裁成 HH:mm。
function clock(ts: number, label?: string) {
  if (label) {
    const value = /\d{2}:\d{2}/.exec(label)
    if (value) return value[0]
  }
  const date = new Date(ts * 1000)
  const options: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
  try {
    return new Intl.DateTimeFormat('zh-CN', { ...options, timeZone: zone() }).format(date)
  } catch {
    return new Intl.DateTimeFormat('zh-CN', options).format(date)
  }
}
// 服务端标签是 RFC3339（2026-12-10T14:05:00+08:00），桌面端给 MM-DD HH:mm，两种都要认。
function dateOf(ts: number, label?: string) {
  const full = /\d{4}-\d{2}-\d{2}/.exec(label ?? '')
  if (full) return full[0].slice(-5)
  const short = /\d{2}-\d{2}/.exec(label ?? '')
  if (short) return short[0]
  // 兜底不用 Intl 的字符串输出：en-CA 在不同 ICU 版本下会给出 12/10 而不是 12-10
  const parts = new Intl.DateTimeFormat('en-CA', { month: '2-digit', day: '2-digit', timeZone: zone() })
    .formatToParts(new Date(ts * 1000))
  const value = (type: string) => parts.find(part => part.type === type)?.value ?? ''
  return value('month') + '-' + value('day')
}
// 当天分钟数（0–1439），用来判断某个桶起点是不是整点 / 整 15 分钟。
function minuteOf(ts: number, label?: string) {
  const time = /\d{2}:\d{2}/.exec(label ?? '')?.[0]
  if (time) {
    const [hour, minute] = time.split(':').map(Number)
    return hour * 60 + minute
  }
  const date = new Date(ts * 1000)
  return date.getHours() * 60 + date.getMinutes()
}
function zone() {
  try {
    new Intl.DateTimeFormat('en-CA', { timeZone: props.data?.timezone }).format(0)
    return props.data?.timezone
  } catch {
    return undefined
  }
}
function range(point: Point) {
  return clock(point.ts, point.time ?? point.start_time) + '–' + clock(point.end_ts, point.end_time) + (point.partial ? '（进行中）' : '')
}
function clockText(point: Point) {
  return clock(point.ts, point.time ?? point.start_time)
}

/*
 * 横轴刻度：窗口起点已分别按整小时 / 整 15 分钟 / 整 5 分钟对齐，
 * 但末桶会把窗口终点推后，于是桶起点可能落在 :30 这样的位置。
 * 所以这里按「墙钟整除」筛刻度：24 小时档取整点（每 4 小时一个），
 * 6 小时档取整小时，1 小时档取整 15 分钟，保证刻度一定是用户要求的整齐时刻；
 * 再用像素间隔在窄屏上自动抽稀。
 * 跨过午夜时当天首个标签补出日期。
 */
const axisTicks = computed(() => {
  const list = points.value
  if (!list.length) return []
  // 该档允许的最小刻度间隔（分钟）：24 小时档 4 小时、6 小时档 1 小时、1 小时档 15 分钟。
  // 三档都是 15 的整数倍，因此落在整 15 分钟网格上的桶也天然满足 24h/1h 的整除条件。
  const step = span.value === '24' ? 240 : span.value === '6' ? 60 : 15
  // 每个标签预留 140px；先按数量估出步长，再逐个校验真实像素间距，两道保险避免窄屏重叠
  const room = Math.max(2, Math.floor(plot.value / 140))
  const candidates: number[] = []
  for (let index = 0; index < list.length; index++) {
    const point = list[index]
    if (minuteOf(point.ts, point.time ?? point.start_time) % step === 0) candidates.push(index)
  }
  // 兜底：万一某档没有任何桶落在整齐时刻上，也要保证轴上有时间标签
  if (!candidates.length) {
    candidates.push(0)
    if (list.length > 1) candidates.push(list.length - 1)
  }
  // 候选太多时按整数倍抽稀，间隔仍保持整齐
  const stride = Math.max(1, Math.ceil(candidates.length / room))
  const ticks: { x: number; text: string; anchor: 'start' | 'middle' | 'end' }[] = []
  let previous = ''
  candidates.forEach((index, order) => {
    if (order % stride) return
    const position = x(index)
    // 抽稀后仍可能因分布不均而靠得太近，这里按像素再拦一次
    if (ticks.length && position - ticks[ticks.length - 1].x < 140) return
    const point = list[index]
    const date = dateOf(point.ts, point.time ?? point.start_time)
    const stamp = date !== previous
    previous = date
    ticks.push({ x: position, text: (stamp ? date + ' ' : '') + clockText(point), anchor: index ? 'middle' : 'start' })
  })
  // 右侧边界用窗口终点收尾，间距不够就干脆不标，避免压到前一个刻度
  const last = list[list.length - 1]
  const previousTick = ticks[ticks.length - 1]
  if (previousTick && right.value - previousTick.x >= 140) {
    const date = dateOf(last.end_ts, last.end_time)
    ticks.push({ x: right.value, text: (date !== previous ? date + ' ' : '') + clock(last.end_ts, last.end_time), anchor: 'end' })
  }
  return ticks
})

function line(series: 'input' | 'output' | 'hit') {
  const value = (point: Point) => y(series === 'hit' ? hit(point) / 100 : point[series] / maximum.value)
  return points.value.map((point, index) => {
    if (!index) return 'M ' + x(index) + ' ' + value(point)
    const midpoint = (x(index - 1) + x(index)) / 2
    return ['C', midpoint, value(points.value[index - 1]), midpoint, value(point), x(index), value(point)].join(' ')
  }).join(' ')
}

function keyboard(event: KeyboardEvent) {
  const index = selected.value ?? 0
  const last = points.value.length - 1
  switch (event.key) {
    case 'ArrowLeft': selected.value = Math.max(0, index - 1); break
    case 'ArrowRight': selected.value = Math.min(last, index + 1); break
    case 'Home': selected.value = 0; break
    case 'End': selected.value = last; break
    case 'Escape': selected.value = undefined; break
    default: return
  }
  event.preventDefault()
}

function hover(event: PointerEvent) {
  const chartX = chartPointerX(event)
  if (chartX == null) return
  selected.value = Math.max(0, Math.min(points.value.length - 1, Math.round((chartX - left) / (right.value - left) * (points.value.length - 1))))
}
</script>

<template>
  <section class="panel trend">
    <div class="section-head">
      <h2>Token 用量与缓存命中率</h2>
      <div class="segmented" aria-label="趋势时间范围"><button v-for="hours in (['24', '6', '1'] as const)" :key="hours" :aria-pressed="span === hours" @click="span = hours; selected = undefined">{{ hours }} 小时</button></div>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="chart-legend">
      <div class="chart-series"><span class="input">输入</span><span class="output">输出</span><span class="cache">命中率</span></div>
      <b>总命中率 <span class="mono">{{ percent(cacheRate) }}</span></b>
    </div>
    <div v-if="points.length" ref="chart" class="chart-content" :class="{ 'is-full': fullWidth }" :style="{ '--chart-aspect': chartWidth / chartHeight }" tabindex="0" aria-label="趋势图，使用左右方向键读取数据" @keydown="keyboard" @blur="selected = undefined">
      <svg :viewBox="`0 0 ${width} ${height}`" aria-hidden="true" @pointermove="hover" @pointerleave="selected = undefined">
        <g v-for="ratio in [0, .25, .5, .75, 1]" :key="ratio" class="axis">
          <text :x="left - 8" :y="y(ratio) + 4" text-anchor="end">{{ Intl.NumberFormat('zh-CN', { notation: 'compact', maximumFractionDigits: 1 }).format(maximum * ratio) }}</text>
          <line :x1="left" :x2="right" :y1="y(ratio)" :y2="y(ratio)" />
          <text :x="right + 8" :y="y(ratio) + 4">{{ ratio * 100 }}%</text>
        </g>
        <g :key="span" class="trend-lines">
          <path :d="line('input')" class="input-line" /><path :d="line('output')" class="output-line" /><path :d="line('hit')" class="cache-line" />
        </g>
        <line v-if="selected != null" :x1="x(selected)" :x2="x(selected)" :y1="top" :y2="bottom" class="chart-cursor" />
        <text v-for="tick in axisTicks" :key="tick.x + tick.text" class="axis" :x="tick.x" :y="height - 6" :text-anchor="tick.anchor">{{ tick.text }}</text>
      </svg>
      <p v-if="!hasData && !active" class="chart-empty">这段时间暂无数据</p>
      <ChartTooltip :anchor="active && selected != null ? x(selected) / width * 100 : undefined" :title="active && range(active)"
        :rows="active ? [['输入 Token', count(active.input)], ['输出 Token', count(active.output)], ['命中率', percent(hit(active))]] : []" />
    </div>
    <p v-else class="empty">{{ data ? '这段时间暂无数据' : '正在读取趋势…' }}</p>
  </section>
</template>

<style scoped>
/*
 * fullWidth 模式下图表由容器决定高度、由组件量出的真实宽高作为 viewBox，
 * 于是绘制区 1:1 铺满整块面板，不再因为等比例内缩而在左右留白。
 * 高度默认 235px，页面可以在自己的断点里用 --chart-height 收窄。
 */
.chart-content.is-full {
  inline-size: 100%;
  max-inline-size: none;
  block-size: var(--chart-height, 235px);
}

.chart-content.is-full svg {
  block-size: 100%;
}
</style>
