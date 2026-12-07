<script setup lang="ts">
import { computed, ref } from 'vue'
import { count, money } from './client'
import ChartTooltip from './ChartTooltip.vue'
import { chartHeight, chartPointerX, chartWidth } from './chart'

export interface Day {
  day: string
  yuan: number | string
  requests: number
}

const props = withDefaults(defineProps<{ days: Day[]; metric?: 'amount' | 'requests' }>(), { metric: 'amount' })
const emit = defineEmits<{ select: [day: string] }>()
const selected = ref<number>()
const left = 64
const right = 558
const top = 15
const bottom = 153
const maximum = computed(() => Math.max(0, ...props.days.map(day => metricValue(day))))
const slot = computed(() => (right - left) / Math.max(1, props.days.length))
const width = computed(() => Math.min(26, slot.value * 0.62))
const ticks = computed(() => maximum.value > 0 ? [0, .25, .5, .75, 1] : [0])
const active = computed(() => selected.value == null ? undefined : props.days[selected.value])
const labels = computed(() => {
  const total = props.days.length
  if (!total) return []
  const step = Math.max(1, Math.ceil(total / 6))
  const indices: number[] = []
  for (let index = 0; index < total; index += step) indices.push(index)
  const last = total - 1
  if (indices[indices.length - 1] !== last) {
    if (last - indices[indices.length - 1] < step / 2) indices.pop()
    indices.push(last)
  }
  return indices
})

function y(ratio: number) { return bottom - (bottom - top) * ratio }
function center(index: number) { return left + slot.value * (index + 0.5) }
function metricValue(day: Day) { return props.metric === 'requests' ? day.requests : Number(day.yuan) }
function height(day: Day) {
  const value = metricValue(day)
  return value > 0 ? Math.max(3, value / maximum.value * (bottom - top)) : 3
}
function tick(value: number) {
  if (props.metric === 'requests') return Intl.NumberFormat('zh-CN', { notation: 'compact', maximumFractionDigits: 1 }).format(value)
  if (!value) return '¥0'
  return '¥' + Number(value.toPrecision(3)).toLocaleString('zh-CN', { maximumFractionDigits: 6 })
}
function amount(value: number | string) {
  const yuan = Number(value)
  return yuan > 0 && yuan < 0.01 ? '¥' + Number(yuan.toPrecision(3)).toLocaleString('zh-CN', { maximumFractionDigits: 8 }) : money(yuan)
}
function dateLabel(index: number) { return props.days[index]?.day.slice(5) ?? '' }
function hover(event: PointerEvent) {
  const chartX = chartPointerX(event)
  if (chartX == null) return
  const index = Math.floor((chartX - left) / slot.value)
  selected.value = Math.max(0, Math.min(props.days.length - 1, index))
}
function choose(index: number) {
  selected.value = index
  const day = props.days[index]
  if (day) emit('select', day.day)
}
function keyboard(event: KeyboardEvent) {
  const index = selected.value ?? 0
  const last = props.days.length - 1
  switch (event.key) {
    case 'ArrowLeft': selected.value = Math.max(0, index - 1); break
    case 'ArrowRight': selected.value = Math.min(last, index + 1); break
    case 'Home': selected.value = 0; break
    case 'End': selected.value = last; break
    case 'Escape': selected.value = undefined; break
    case 'Enter': case ' ': choose(selected.value ?? 0); break
    default: return
  }
  event.preventDefault()
}
</script>

<template>
  <div v-if="days.length" class="chart-content" :style="{ '--chart-aspect': chartWidth / chartHeight }" tabindex="0" :aria-label="`${metric === 'requests' ? '每日请求量' : '每日消耗'}柱状图，使用左右方向键读取数据，回车查看当日流水`" @keydown="keyboard" @blur="selected = undefined">
    <svg class="day-bars" :viewBox="`0 0 ${chartWidth} ${chartHeight}`" aria-hidden="true" @pointermove="hover" @pointerleave="selected = undefined">
      <g v-for="ratio in ticks" :key="ratio" class="axis">
        <text x="56" :y="y(ratio) + 4" text-anchor="end">{{ tick(maximum * ratio) }}</text>
        <line :x1="left" :x2="right" :y1="y(ratio)" :y2="y(ratio)" />
      </g>
      <rect v-if="selected != null" class="bar-column" :x="left + slot * selected" :y="top" :width="slot" :height="bottom - top" />
      <rect v-for="(day, index) in days" :key="day.day" :class="{ zero: !metricValue(day), active: selected === index }"
        :x="center(index) - width / 2" :y="bottom - height(day)" :width="width" :height="height(day)" rx="2" @click="choose(index)" />
      <text v-for="index in labels" :key="index" class="axis" :x="center(index)" y="171" text-anchor="middle">{{ dateLabel(index) }}</text>
    </svg>
    <ChartTooltip :anchor="active && selected != null ? center(selected) / chartWidth * 100 : undefined" :title="active?.day"
      :rows="active ? [['消耗', amount(active.yuan)], ['请求', count(active.requests) + ' 次']] : []" />
  </div>
  <p v-else class="empty">本周期暂无消耗</p>
</template>
