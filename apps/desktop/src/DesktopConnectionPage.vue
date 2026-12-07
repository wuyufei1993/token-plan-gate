<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AccessPanel from '@token-plan-gate/ui/AccessPanel.vue'
import { adminClient, count, errorText, money, type RuntimeStatus } from '@token-plan-gate/ui/client'
import type { Trends } from '@token-plan-gate/ui/TrendChart.vue'
import DesktopIcon from './DesktopIcon.vue'

const props = defineProps<{
  runtime?: RuntimeStatus
  configured?: boolean
  hasEnabledModels: boolean
  updating: boolean
  runtimeError: string
}>()
const emit = defineEmits<{ change: []; navigate: [id: string, target?: string] }>()
const api = inject(adminClient)!
const trends = ref<Trends>()
const trendsError = ref('')
const now = ref(Date.now())
const observedAt = ref(Date.now())
let clockTimer: number | undefined
let refreshTimer: number | undefined
let busy = false

watch(() => props.runtime, () => { observedAt.value = Date.now() }, { immediate: true })
const uptime = computed(() => {
  const initial = props.runtime?.uptime_seconds
  if (!props.runtime?.running || initial == null) return '—'
  const total = Math.max(0, Math.floor(initial + (now.value - observedAt.value) / 1000))
  const hours = Math.floor(total / 3600).toString().padStart(2, '0')
  const minutes = Math.floor(total % 3600 / 60).toString().padStart(2, '0')
  const seconds = (total % 60).toString().padStart(2, '0')
  return `${hours}:${minutes}:${seconds}`
})
const todayTokens = computed(() => {
  const midnight = new Date(now.value)
  midnight.setHours(0, 0, 0, 0)
  const start = midnight.getTime() / 1000
  return (trends.value?.hours ?? []).filter(point => point.ts >= start)
    .reduce((sum, point) => sum + point.input + point.output + point.cached, 0)
})
const sparkPath = computed(() => {
  const points = (trends.value?.hours ?? []).slice(-8)
  if (!points.length) return ''
  const values = points.map(point => point.input + point.output + point.cached)
  const maximum = Math.max(1, ...values)
  return values.map((value, index) => {
    const x = 2 + index * 126 / Math.max(1, values.length - 1)
    const y = 32 - value / maximum * 26
    return `${index ? 'L' : 'M'}${x.toFixed(1)} ${y.toFixed(1)}`
  }).join(' ')
})
const localOnly = computed(() => {
  const host = props.runtime?.host
  return host === '127.0.0.1' || host === '::1' || host === 'localhost'
})

function compact(value: number) {
  return Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 1 }).format(value)
}
async function refreshToday() {
  if (busy || document.hidden) return
  busy = true
  try {
    trends.value = await api.request<Trends>('/admin/trends')
    trendsError.value = ''
  } catch (error) {
    trendsError.value = errorText(error)
  } finally {
    busy = false
  }
}
function visibility() { if (!document.hidden) void refreshToday() }
onMounted(() => {
  void refreshToday()
  clockTimer = window.setInterval(() => { now.value = Date.now() }, 1000)
  refreshTimer = window.setInterval(refreshToday, 30_000)
  document.addEventListener('visibilitychange', visibility)
})
onBeforeUnmount(() => {
  window.clearInterval(clockTimer)
  window.clearInterval(refreshTimer)
  document.removeEventListener('visibilitychange', visibility)
})
</script>

<template>
  <div class="desktop-connection-page">
    <section class="connection-status" :class="{ running: props.runtime?.running, stopped: props.runtime && !props.runtime.running }" aria-labelledby="desktop-gateway-title">
      <div class="status-main">
        <span class="live-pill" role="status"><i />{{ props.runtime ? props.runtime.running ? '运行中' : '已停止' : '读取中' }}</span>
        <h2 id="desktop-gateway-title">{{ props.runtime ? props.runtime.running ? '网关已就绪' : '网关尚未运行' : '正在读取网关状态' }}</h2>
        <p>{{ props.runtime?.running ? '客户端可以通过本机地址安全访问上游模型。' : '启动网关后，即可在客户端中使用接入配置。' }}</p>
      </div>
      <div class="status-side">
        <dl v-if="props.runtime" class="runtime-facts"><div><dt>运行时长</dt><dd>{{ uptime }}</dd></div></dl>
        <button class="primary gateway-toggle" type="button" :disabled="props.updating || !props.runtime" @click="emit('change')">
          <DesktopIcon :name="props.runtime?.running ? 'stop' : 'play'" :size="15" />
          {{ props.updating ? '处理中…' : props.runtime?.running ? '停止网关' : props.runtimeError ? '重试' : '启动网关' }}
        </button>
      </div>
    </section>
    <p v-if="props.runtimeError" class="status-error error" role="alert">{{ props.runtimeError }} <button type="button" class="link-button" @click="emit('navigate', 'settings', 'listen')">更改端口</button></p>

    <div class="connection-grid">
      <AccessPanel class="access-card" :address="props.runtime?.address" partial-mask desktop>
        <p v-if="props.configured === false" class="notice">首次使用，请先<button type="button" class="link-button" @click="emit('navigate', 'settings', 'upstream')">录入上游 Key</button>。</p>
        <p v-else-if="props.configured && !props.hasEnabledModels" class="notice">上游 Key 已设置。<button type="button" class="link-button" @click="emit('navigate', 'models')">读取并启用模型</button></p>
        <p v-else-if="props.configured && props.runtime && !props.runtime.running" class="notice">启动网关后，复制接入信息到客户端。</p>
        <p v-if="props.runtime?.host" class="security-note" :class="{ remote: !localOnly }"><DesktopIcon name="shield" :size="15" />{{ localOnly ? '仅监听本机地址，密钥不会离开此设备' : '当前允许其他设备访问，请仅在可信网络中使用' }}</p>
      </AccessPanel>

      <section class="panel steps-card" aria-labelledby="desktop-steps-title">
        <div class="steps-heading"><h2 id="desktop-steps-title">三步完成接入</h2><span>约 1 分钟</span></div>
        <ol class="connection-steps">
          <li><span>1</span><div><strong>复制接入配置</strong><p>填入 Base URL 和 API Key</p></div></li>
          <li><span>2</span><div><strong>选择 API 协议</strong><p>OpenAI Chat / Responses · Anthropic</p></div></li>
          <li><span>3</span><div><strong>发送一条测试消息</strong><p>在活动记录中确认请求成功</p></div></li>
        </ol>
      </section>
    </div>

    <button class="today-card" type="button" @click="emit('navigate', 'usage')">
      <span class="today-title"><small>今日概览</small><strong>{{ money(trends?.today?.yuan) }}</strong></span>
      <span><small>请求</small><strong>{{ count(trends?.today?.requests) }}</strong></span>
      <span><small>Token</small><strong>{{ trends ? compact(todayTokens) : '—' }}</strong></span>
      <span class="today-sparkline" aria-hidden="true"><svg v-if="sparkPath" viewBox="0 0 130 36" preserveAspectRatio="none"><path :d="sparkPath" /></svg></span>
      <span class="view-usage">查看用量<DesktopIcon name="arrow" :size="15" /></span>
    </button>
    <p v-if="trendsError" class="error" role="alert">今日概览读取失败：{{ trendsError }}</p>
  </div>
</template>

<style scoped>
.desktop-connection-page { inline-size: 100%; container: connection / inline-size; }
.connection-status { position: relative; display: flex; align-items: center; justify-content: space-between; gap: 24px; min-block-size: 142px; padding: 24px 26px; border: 1px solid color-mix(in srgb, var(--brand) 18%, var(--line)); border-radius: var(--radius); background: linear-gradient(135deg, var(--hero), var(--hero-end)); color: var(--hero-text); overflow: clip; }
.connection-status::after { content: ''; position: absolute; inline-size: 220px; block-size: 220px; inset: -100px -60px auto auto; border: 1px solid color-mix(in srgb, var(--brand) 12%, transparent); border-radius: 50%; box-shadow: 0 0 0 32px color-mix(in srgb, var(--brand) 4%, transparent), 0 0 0 64px color-mix(in srgb, var(--brand) 3%, transparent); pointer-events: none; }
.connection-status.stopped { border-color: var(--line); background: var(--panel-alt); color: var(--text); }
.status-main, .status-side { position: relative; z-index: 1; }
.live-pill { display: inline-flex; align-items: center; gap: 6px; padding: 4px 8px; border: 1px solid color-mix(in srgb, var(--success) 25%, transparent); border-radius: 20px; background: var(--success-bg); color: var(--success); font-size: 10px; font-weight: 650; }
.live-pill i { inline-size: 6px; block-size: 6px; border-radius: 50%; background: currentColor; }
.stopped .live-pill { border-color: var(--line); background: var(--panel); color: var(--muted); }
.status-main h2 { margin-block: 10px 5px; font-size: 23px; letter-spacing: -.025em; }
.status-main p { color: var(--hero-muted); font-size: 12px; }
.stopped .status-main p { color: var(--muted); }
.status-side { display: flex; align-items: center; gap: 26px; }
.runtime-facts > div { display: grid; gap: 5px; }
.runtime-facts dt { color: var(--hero-muted); font-size: 10px; }
.runtime-facts dd { margin: 0; color: var(--hero-text); font-family: var(--mono); font-size: 12px; }
.gateway-toggle { gap: 7px; min-block-size: 38px; padding: 8px 14px; font-size: 12px; }
.status-error { font-size: 11px; }
.status-error .link-button { font-size: inherit; }
.connection-grid { display: grid; grid-template-columns: minmax(0, 1.5fr) minmax(250px, .8fr); gap: 16px; margin-block-start: 16px; }
.access-card, .steps-card { min-inline-size: 0; }
.steps-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-block-end: 16px; }
.steps-heading h2 { font-size: 15px; }
.steps-heading > span { color: var(--muted); font-size: 10px; }
.connection-steps { display: grid; gap: 16px; margin: 0; padding: 0; list-style: none; }
.connection-steps li { position: relative; display: flex; align-items: flex-start; gap: 11px; }
.connection-steps li:not(:last-child)::after { content: ''; position: absolute; inset: 28px auto -13px 12px; border-inline-start: 1px solid var(--line); }
.connection-steps li > span { position: relative; z-index: 1; display: grid; place-items: center; flex: none; inline-size: 25px; block-size: 25px; border: 1px solid color-mix(in srgb, var(--brand) 20%, var(--line)); border-radius: 50%; background: var(--hero); color: var(--brand); font-family: var(--mono); font-size: 10px; }
.connection-steps strong { display: block; margin-block-start: 2px; font-size: 12px; }
.connection-steps p { margin-block-start: 4px; color: var(--muted); font-size: 10px; }
.security-note { display: flex; align-items: center; gap: 7px; margin-block-start: 14px; color: var(--success); font-size: 10px; }
.security-note.remote { color: var(--notice); }
.today-card { display: grid; grid-template-columns: 1.15fr .7fr .8fr 1.1fr auto; align-items: center; gap: 22px; inline-size: 100%; min-block-size: 80px; margin-block-start: 16px; padding: 14px 21px; border: 1px solid var(--line); border-radius: var(--radius); background: var(--panel); text-align: left; transition: border-color 150ms ease, box-shadow 150ms ease; }
.today-card:hover { border-color: color-mix(in srgb, var(--brand) 35%, var(--line)); box-shadow: 0 6px 18px color-mix(in srgb, var(--brand) 7%, transparent); }
.today-card > span:not(.today-sparkline, .view-usage) { display: grid; gap: 4px; }
.today-card small { color: var(--muted); font-size: 10px; }
.today-card strong { font-family: var(--mono); font-size: 15px; font-weight: 650; }
.today-title strong { color: var(--brand); font-size: 19px; }
.today-sparkline { display: block; block-size: 36px; }
.today-sparkline svg { display: block; inline-size: 100%; block-size: 100%; }
.today-sparkline path { fill: none; stroke: var(--brand); stroke-width: 2; vector-effect: non-scaling-stroke; }
.view-usage { display: inline-flex; align-items: center; gap: 5px; color: var(--brand); font-size: 11px; font-weight: 650; white-space: nowrap; }
.error { margin-block-start: 12px; }
@container connection (max-width: 850px) { .runtime-facts { display: none; } }
@container connection (max-width: 700px) {
  .connection-grid { grid-template-columns: 1fr; }
  .today-card { grid-template-columns: 1fr 1fr 1fr auto; }
  .today-sparkline { display: none; }
}
@container connection (max-width: 560px) { .connection-status { align-items: flex-start; flex-direction: column; } }
@media (prefers-reduced-motion: no-preference) {
  .desktop-connection-page { animation: connection-enter 160ms ease-out; }
  .running .live-pill i { animation: connection-pulse 1.7s ease-out 2; }
  .today-sparkline path { stroke-dasharray: 180; animation: connection-line 700ms ease-out both; }
}
@keyframes connection-enter { from { opacity: 0; translate: 0 5px; } }
@keyframes connection-pulse { 35% { box-shadow: 0 0 0 5px color-mix(in srgb, var(--success) 18%, transparent); } }
@keyframes connection-line { from { stroke-dashoffset: 180; } to { stroke-dashoffset: 0; } }
</style>
