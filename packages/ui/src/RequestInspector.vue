<script setup lang="ts">
import { computed, inject, onMounted, ref, useId, watch } from 'vue'
import CopyButton from './CopyButton.vue'
import { adminClient, count, duration, errorText, money, timeLabel } from './client'
import { OUTPUT_RATE_HINT, outputRateLabel } from './latency'
import { stateLabel, type CapturedContent, type RequestDetail } from './requests'

const props = defineProps<{ id: string; backLabel: string }>()
const emit = defineEmits<{ close: [] }>()
const api = inject(adminClient)!
const row = ref<RequestDetail>()
const error = ref('')
const tab = ref('summary')
const headingId = useId()
const backButton = ref<HTMLButtonElement>()
const sse = computed(() => row.value?.response?.sse)
const sseTruncated = computed(() => {
  const value = sse.value
  // 桌面版存成 {text, truncated} 对象；web 版存成字符串，标记在同侧的 sse_truncated 上。
  if (typeof value === 'object' && value) return !!value.truncated
  return !!row.value?.response?.sse_truncated
})
const sseText = computed(() => {
  const value = sse.value
  if (!value) return ''
  return typeof value === 'string' ? value : value.raw ?? value.text ?? value.data ?? text(value)
})
const tabs = computed(() => [
  ['summary', '概览'], ['request', '请求'], ['response', '响应'],
  // SSE 被整体裁空时正文为空，页签会消失；此时提示改在「响应」页签内显示。
  ...(sseText.value ? [['sse', 'SSE 事件']] : []),
])
const part = computed(() => tab.value === 'request' ? row.value?.request : row.value?.response)
const headerText = computed(() => part.value ? headers(part.value) : '')
const bodyText = computed(() => text(part.value?.body))
const summaryOnly = computed(() => row.value && !row.value.request && !row.value.response)

onMounted(() => {
  backButton.value?.focus({ preventScroll: true })
})

watch(() => props.id, async (id, _, onCleanup) => {
  let active = true
  onCleanup(() => { active = false })
  row.value = undefined
  error.value = ''
  tab.value = 'summary'
  try {
    const current = await api.request<RequestDetail>('/admin/requests/' + encodeURIComponent(id))
    if (active) row.value = current
  } catch (cause) {
    if (active) error.value = errorText(cause)
  }
}, { immediate: true })

function text(value: unknown): string {
  if (value == null) return ''
  if (typeof value === 'string') {
    try { return JSON.stringify(JSON.parse(value), null, 2) } catch { return value }
  }
  return JSON.stringify(value, null, 2)
}

function headers(value: CapturedContent): string {
  const entries = Array.isArray(value.headers) ? value.headers : Object.entries(value.headers ?? {})
  return entries.map(([name, field]) => {
    const sensitive = /(?:^|[-_])(?:authorization|cookie2?|token|secret|password|credential|api[-_]?key|key)(?:$|[-_])/i
    return name + ': ' + (sensitive.test(name) ? '[已隐藏]' : field)
  }).join('\n')
}
</script>

<template>
  <section class="request-detail" :aria-labelledby="headingId" @keydown.esc.prevent="emit('close')">
    <button ref="backButton" type="button" class="detail-back" @click="emit('close')">
      <span aria-hidden="true">←</span><span>{{ `返回${backLabel}` }}</span>
    </button>
    <header class="detail-heading">
      <h1 :id="headingId">请求详情</h1>
      <template v-if="row">
        <div class="detail-identity">
          <strong class="mono">{{ row.model || '—' }}</strong>
          <span class="detail-state" :class="{ 'is-success': row.status === 'completed', 'is-failure': row.status && row.status !== 'completed' }">{{ stateLabel(row.status) }}</span>
          <span class="detail-http mono">HTTP {{ row.http_status ?? '—' }}</span>
        </div>
        <dl class="detail-metadata">
          <div><dt>请求 ID</dt><dd><code>{{ row.request_id }}</code><CopyButton :value="row.request_id" label="复制 ID" /></dd></div>
          <div><dt>请求时间</dt><dd>{{ timeLabel(row.time) }}</dd></div>
        </dl>
      </template>
    </header>
    <p v-if="error" role="alert" class="error">{{ error }}</p>
    <p v-else-if="!row" role="status" class="muted">正在读取详情…</p>
    <template v-else>
      <p v-if="row.error" class="error">{{ row.error }}</p>
      <div class="detail-tabs" role="group" aria-label="详情选项">
        <button v-for="[id, label] in tabs" :key="id" type="button" :aria-pressed="tab === id" @click="tab = id">{{ label }}</button>
      </div>
      <div :key="tab" class="detail-content">
        <template v-if="tab === 'summary'">
          <p v-if="summaryOnly" class="notice">该记录仅保留摘要</p>
          <dl class="detail-metrics">
            <div><dt>总耗时</dt><dd>{{ duration(row.duration_ms) }}</dd></div>
            <div><dt>首字耗时</dt><dd>{{ duration(row.first_token_ms) }}</dd></div>
            <div><dt>输出 TPS</dt><dd :title="OUTPUT_RATE_HINT">{{ outputRateLabel(row) }}</dd></div>
            <div><dt>总消耗</dt><dd>{{ money(row.yuan, 8) }}</dd></div>
          </dl>
          <section class="detail-section">
            <h2>Token 与费用</h2>
            <p v-if="row.response?.usage_reported === false || (row.input_tokens == null && row.output_tokens == null)" class="notice">未上报用量</p>
            <table class="detail-usage">
              <thead><tr><th scope="col">项目</th><th scope="col">Token</th><th scope="col">消耗</th></tr></thead>
              <tbody>
                <tr><th scope="row">输入</th><td>{{ count(row.input_tokens) }}</td><td>{{ money(row.input_yuan, 8) }}</td></tr>
                <tr><th scope="row">输出</th><td>{{ count(row.output_tokens) }}</td><td>{{ money(row.output_yuan, 8) }}</td></tr>
                <tr><th scope="row">缓存命中</th><td>{{ count(row.cached_tokens) }}</td><td>{{ money(row.cache_yuan, 8) }}</td></tr>
              </tbody>
            </table>
          </section>
          <section class="detail-section">
            <h2>调用信息</h2>
            <dl class="detail-metrics call-facts">
              <div><dt>来源 IP</dt><dd>{{ row.client_ip || '—' }}</dd></div>
              <div><dt>调用方式</dt><dd>{{ row.stream == null ? '—' : row.stream ? '流式' : '普通' }}</dd></div>
              <div><dt>计费时段</dt><dd>{{ row.peak == null ? '—' : row.peak ? '峰时' : '谷时' }}</dd></div>
            </dl>
          </section>
        </template>
        <section v-else-if="tab === 'sse'" class="detail-section">
          <div class="section-head"><h2>SSE 事件</h2><CopyButton :value="sseText" /></div>
          <p v-if="sseTruncated" class="notice">SSE 事件已截断</p>
          <pre tabindex="0" aria-label="SSE 事件原文">{{ sseText }}</pre>
        </section>
        <template v-else-if="part">
          <div class="detail-start-line">
            <code v-if="tab === 'request'">{{ [part.method, part.path, part.protocol].filter(Boolean).join(' ') || '—' }}</code>
            <code v-else>{{ [part.protocol, part.http_status ?? row.http_status].filter(Boolean).join(' ') || '—' }}</code>
          </div>
          <section class="detail-section">
            <div class="section-head"><h2>{{ tab === 'request' ? '请求头' : '响应头' }}</h2><CopyButton v-if="headerText" :value="headerText" /></div>
            <pre v-if="headerText" tabindex="0" :aria-label="tab === 'request' ? '请求头' : '响应头'">{{ headerText }}</pre>
            <p v-else class="detail-missing">未采集</p>
          </section>
          <section class="detail-section">
            <div class="section-head"><h2>{{ tab === 'response' && row.stream ? '流式响应摘要' : '正文' }}</h2><CopyButton v-if="bodyText" :value="bodyText" /></div>
            <p v-if="part.truncated || part.body_truncated" class="notice">正文已截断</p>
            <!-- SSE 被整体裁空时没有独立页签，提示必须留在这里，否则用户无从得知内容丢失。 -->
            <p v-if="tab === 'response' && sseTruncated && !sseText" class="notice">SSE 事件已截断，内容未保留</p>
            <pre v-if="bodyText" tabindex="0" :aria-label="tab === 'response' && row.stream ? '流式响应摘要' : '正文'">{{ bodyText }}</pre>
            <p v-else class="detail-missing">未采集</p>
          </section>
        </template>
        <p v-else class="detail-missing">{{ summaryOnly ? '该记录仅保留摘要' : tab === 'request' ? '未采集请求内容' : '未采集响应内容' }}</p>
      </div>
    </template>
  </section>
</template>

<style scoped>
.request-detail { --detail-pad: clamp(14px, 2.8vw, 32px); animation: show 150ms ease-out both; }
.request-detail > .error, .request-detail > .muted { margin-block: 12px; }
.detail-back {
  gap: 8px;
  margin: 0 0 12px;
  padding-inline: 8px 12px;
  color: var(--brand);
  background: transparent;
  border-color: transparent;
  transition: background 120ms ease;
}
.detail-back:hover { background: var(--panel); }
.detail-heading {
  padding: var(--detail-pad);
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--radius) var(--radius) 0 0;
}
.detail-heading h1 { font-size: clamp(22px, 3vw, 28px); }
.detail-identity, .detail-metadata, .detail-metadata dd {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
}
.detail-identity { gap: 6px 10px; margin-top: 12px; }
.detail-identity strong { font-size: 16px; overflow-wrap: anywhere; }
.detail-state, .detail-http { padding: 3px 8px; border-radius: 5px; font-size: 12px; }
.detail-state { color: var(--muted); background: var(--panel-alt); font-weight: 650; }
.detail-state.is-success { color: var(--success); background: var(--success-bg); }
.detail-state.is-failure { color: var(--error); background: var(--error-bg); }
.detail-http { color: var(--muted); border: 1px solid var(--line); }
.detail-metadata { gap: 12px 32px; margin-top: 16px; }
.detail-metadata > div { min-width: 0; }
.detail-metadata dd { gap: 5px 8px; font-size: 13px; }
.request-detail :deep(.copy-action button) { min-height: 30px; font-size: 12px; }
.detail-tabs {
  position: sticky;
  top: var(--sticky-top);
  z-index: 1;
  display: flex;
  gap: clamp(3px, 1.5vw, 18px);
  padding: 0 var(--detail-pad);
  background: var(--panel);
  border: 1px solid var(--line);
  border-top: 0;
}
.detail-tabs button {
  min-height: 45px;
  padding: 0 clamp(8px, 1.4vw, 14px);
  border: 0;
  border-radius: 0;
  box-shadow: inset 0 -2px transparent;
  background: transparent;
  color: var(--muted);
  font-size: 14px;
  transition: color 120ms ease, box-shadow 120ms ease;
}
.detail-tabs button:hover, .detail-tabs button[aria-pressed="true"] { color: var(--brand); }
.detail-tabs button[aria-pressed="true"] { box-shadow: inset 0 -2px var(--brand); font-weight: 650; }
.detail-tabs button:focus-visible { outline-offset: -4px; }
.detail-content {
  display: grid;
  gap: clamp(16px, 3vw, 28px);
  padding: var(--detail-pad);
  border: 1px solid var(--line);
  border-top: 0;
  border-radius: 0 0 var(--radius) var(--radius);
  background: var(--panel);
}
.detail-content > * { min-width: 0; }
.detail-metrics { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 10px; }
/* 调用信息只有三项，别继承概览的四列而空出一格。 */
.call-facts { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.detail-metrics > div { padding: clamp(8px, 2vw, 16px); background: var(--panel-alt); border-radius: 7px; }
.detail-metrics dd { font-size: clamp(13px, 2vw, 22px); font-weight: 650; }
.call-facts dd { font-size: 14px; font-weight: 400; }
.detail-section { display: grid; gap: 8px; }
.detail-section h2 { font-size: 15px; }
.detail-usage tbody th { background: transparent; color: var(--text); font-size: 13px; font-weight: 500; }
.detail-usage :is(td, th) { padding-inline: clamp(6px, 2vw, 12px); white-space: normal; overflow-wrap: anywhere; }
.detail-usage :is(td, th):not(:first-child) { text-align: right; }
.detail-usage td { font: 13px var(--mono); font-variant-numeric: tabular-nums; }
.detail-start-line, .detail-missing {
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: 7px;
  color: var(--muted);
  font-size: 13px;
  overflow-wrap: anywhere;
}
.detail-start-line { color: var(--text); }
.detail-section pre {
  max-height: min(55dvh, 34rem);
  overflow: auto;
  overscroll-behavior: contain;
  border: 1px solid var(--line);
  background: var(--panel-alt);
  font-size: 13px;
}
@media (max-width: 480px) {
  .detail-metrics { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .call-facts { grid-template-columns: minmax(0, 1.5fr) repeat(2, minmax(0, 1fr)); }
}
</style>
