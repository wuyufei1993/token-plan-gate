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
}
export interface Trends {
  today?: { date: string; yuan: number; requests?: number }
  timezone?: string
  hours?: Point[]
  windows?: { '6'?: Point[]; '1'?: Point[] }
}

const props = defineProps<{ data?: Trends; error?: string; fullWidth?: boolean }>()
const chart = useTemplateRef<HTMLElement>('chart')
const width = ref(chartWidth)
const height = computed(() => props.fullWidth ? 235 : chartHeight)
watchEffect(onCleanup => {
  const element = chart.value
  if (!props.fullWidth || !element) {
    width.value = chartWidth
    return
  }
  const resize = () => { width.value = element.clientWidth || chartWidth }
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

function x(index: number) { return left + (right.value - left) * index / Math.max(1, points.value.length - 1) }
function y(ratio: number) { return bottom.value - (bottom.value - top) * ratio }
function hit(point: Point) { return point.input ? Math.min(point.input, point.cached) * 100 / point.input : 0 }
function percent(value: number) { return value.toFixed(1) + '%' }

function range(point: Point) {
  const time = (ts: number, label?: string) => {
    if (label) {
      const value = /\d{2}:\d{2}/.exec(label)
      if (value) return value[0]
    }
    const date = new Date(ts * 1000)
    const options: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
    try {
      return new Intl.DateTimeFormat('zh-CN', { ...options, timeZone: props.data?.timezone }).format(date)
    } catch {
      return new Intl.DateTimeFormat('zh-CN', options).format(date)
    }
  }
  return time(point.ts, point.time ?? point.start_time) + '–' + time(point.end_ts, point.end_time)
}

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
    <div v-if="points.length" ref="chart" class="chart-content" :style="{ '--chart-aspect': chartWidth / chartHeight }" tabindex="0" aria-label="趋势图，使用左右方向键读取数据" @keydown="keyboard" @blur="selected = undefined">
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
        <text class="axis" :x="left" :y="height - 6">{{ range(points[0]).split('–')[0] }}</text>
        <text class="axis" :x="right" :y="height - 6" text-anchor="end">{{ range(points[points.length - 1]).split('–')[1] }}</text>
      </svg>
      <p v-if="!hasData && !active" class="chart-empty">这段时间暂无数据</p>
      <ChartTooltip :anchor="active && selected != null ? x(selected) / width * 100 : undefined" :title="active && range(active)"
        :rows="active ? [['输入 Token', count(active.input)], ['输出 Token', count(active.output)], ['命中率', percent(hit(active))]] : []" />
    </div>
    <p v-else class="empty">{{ data ? '这段时间暂无数据' : '正在读取趋势…' }}</p>
  </section>
</template>
