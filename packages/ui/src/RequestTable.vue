<script setup lang="ts">
import { computed, useTemplateRef, watch } from 'vue'
import { compactDuration, count, duration, money, timeLabel } from './client'
import { durationTier, firstTokenTier, OUTPUT_RATE_HINT, outputRateParts, outputRateLabel, type LatencyTier } from './latency'
import { stateLabel, type RequestRow } from './requests'

const props = defineProps<{ rows: RequestRow[]; busy?: boolean }>()
const emit = defineEmits<{ select: [id: string, trigger: HTMLButtonElement] }>()
const compactTokens = new Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 1 })
const scroll = useTemplateRef<HTMLElement>('scroll')

/**
 * 每行的性能档位与文案只算一次：模板里三处都要用（色条、两个数值、悬浮提示），
 * 逐处调用会重复做同样的分档与除法。
 */
const view = computed(() => props.rows.map(row => {
  const head = firstTokenTier(row.first_token_ms)
  const tail = durationTier(row.duration_ms)
  return {
    row,
    headClass: tierClass(head),
    tailClass: tierClass(tail),
    // 没有首字（非流式）时色条整条按总耗时着色。
    barClass: ['from-' + (head ?? tail ?? 'none'), 'to-' + (tail ?? 'none')],
    first: compactDuration(row.first_token_ms),
    total: compactDuration(row.duration_ms),
    rate: outputRateParts(row),
    label: `首字 ${duration(row.first_token_ms)} · 总耗时 ${duration(row.duration_ms)} · 输出 ${outputRateLabel(row)}`,
  }
}))

watch(() => props.rows, () => scroll.value?.scrollTo({ top: 0 }), { flush: 'post' })

function uncachedInputCount(row: RequestRow) {
  if (row.input_tokens == null) return count(row.input_tokens)
  return count(Math.max(0, row.input_tokens - (row.cached_tokens ?? 0)))
}

function tokenBreakdown(row: RequestRow) {
  return `未缓存输入 ${uncachedInputCount(row)} · 输出 ${count(row.output_tokens)} · 缓存命中 ${count(row.cached_tokens)}`
}

function tierClass(tier: LatencyTier | null) {
  return 'is-' + (tier ?? 'none')
}

function select(id: string, event: MouseEvent) {
  if (event.currentTarget instanceof HTMLButtonElement) emit('select', id, event.currentTarget)
}
</script>

<template>
  <div ref="scroll" class="table-scroll list-scroll" role="region" aria-label="请求列表" tabindex="0">
    <table class="request-table">
      <thead>
        <tr>
          <th>时间</th><th>模型</th><th>来源 IP</th><th>类型</th><th>Token</th><th>消耗</th>
          <!-- TPS 口径容易误读成「首字之后的解码速度」，在表头说明一次，避免逐行加提示。 -->
          <th :title="OUTPUT_RATE_HINT">性能</th>
          <th>状态</th><th>操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="item in view" :key="item.row.request_id">
          <td class="mono">{{ timeLabel(item.row.time) }}</td>
          <td class="mono">{{ item.row.model || '—' }}</td>
          <td class="mono">{{ item.row.client_ip || '—' }}</td>
          <td>{{ item.row.stream == null ? '—' : item.row.stream ? '流式' : '普通' }}</td>
          <td class="mono">
            <div class="request-tokens" role="img" :aria-label="tokenBreakdown(item.row)" :title="tokenBreakdown(item.row)">
              <div class="token-io" aria-hidden="true">
                <span class="token-count"><span class="token-input-arrow">↓</span>{{ uncachedInputCount(item.row) }}</span>
                <span class="token-count"><span class="token-output-arrow">↑</span>{{ count(item.row.output_tokens) }}</span>
              </div>
              <span class="token-count token-cache" :class="{ 'token-cache-empty': item.row.cached_tokens == null || item.row.cached_tokens === 0 }" aria-hidden="true">
                <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.25" focusable="false">
                  <rect x="1.5" y="2" width="13" height="3.5" rx="1" />
                  <path d="M3 5.5V12a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1V5.5M6 8.5h4" />
                </svg>
                {{ item.row.cached_tokens == null ? count(item.row.cached_tokens) : compactTokens.format(item.row.cached_tokens) }}
              </span>
            </div>
          </td>
          <td class="mono" :title="money(item.row.yuan, 8)">{{ money(item.row.yuan) }}</td>
          <td class="mono">
            <div class="request-latency" :title="item.label">
              <span class="latency-bar" :class="item.barClass" aria-hidden="true"></span>
              <dl class="latency-facts">
                <dt>首字</dt>
                <dd :class="item.headClass">{{ item.first }}</dd>
                <dt>总耗时</dt>
                <dd :class="item.tailClass">{{ item.total }}</dd>
                <dt>输出 TPS</dt>
                <!-- 单位与数值之间用不间断空格：Vue 编译会吃掉标签首尾的普通空白，
                     只有 &nbsp; 能留在文本流里，复制与朗读才拿得到分隔。 -->
                <dd :class="['latency-rate', { 'is-none': !item.rate.unit }]">{{ item.rate.value }}<span v-if="item.rate.unit" class="latency-unit">&nbsp;{{ item.rate.unit }}</span></dd>
              </dl>
            </div>
          </td>
          <td><span class="state" :class="{ success: item.row.status === 'completed' }">{{ stateLabel(item.row.status) }}</span><small class="mono">{{ item.row.http_status ?? '—' }}</small></td>
          <td><button type="button" class="link-button" @click="select(item.row.request_id, $event)">详情</button></td>
        </tr>
        <tr v-if="!view.length"><td colspan="9" class="empty">{{ busy ? '正在读取请求…' : '没有符合条件的请求' }}</td></tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.request-tokens {
  --token-input-color: #00805e;
  --token-output-color: #7447c7;
  --token-cache-color: #006f92;
  display: inline-grid;
  justify-items: start;
  gap: 2px;
}
[data-theme="dark"] .request-tokens {
  --token-input-color: #00c99a;
  --token-output-color: #a87aff;
  --token-cache-color: #36caff;
}
.token-io { display: flex; gap: 10px; }
.token-count { display: inline-flex; align-items: center; gap: 4px; }
.token-input-arrow, .token-output-arrow { font: 18px/1 system-ui, sans-serif; }
.token-input-arrow { color: var(--token-input-color); }
.token-output-arrow { color: var(--token-output-color); }
.token-cache { color: var(--token-cache-color); }
.token-cache-empty { color: var(--muted); }

/* ---------- 性能列 ---------- */

.request-latency {
  /* 分档色只在这一处定义：列表靠颜色纵向扫视，色条与数值共用同一套档位。 */
  --latency-none: var(--muted);
  --latency-good: #0d7a5c;
  --latency-warn: #8a5a12;
  --latency-slow: #a8431a;
  --latency-critical: #a02231;
  display: flex;
  align-items: stretch;
  gap: 7px;
}
[data-theme="dark"] .request-latency {
  --latency-good: #4ed7ac;
  --latency-warn: #e8bb55;
  --latency-slow: #ffa06b;
  --latency-critical: #ff8a9b;
}

/* 竖条上端取首字档、下端取总耗时档（见 view 里的 barClass），
   40%–60% 之间过渡，避免两段硬切割裂感；没有首字时 from === to，退化为纯色。 */
.latency-bar {
  flex: none;
  inline-size: 3px;
  border-radius: 999px;
  background: var(--latency-none);
  opacity: .85;
}
.latency-bar.from-none { background: var(--latency-none); }
.latency-bar.from-good { background: linear-gradient(to bottom, var(--latency-good) 40%, var(--latency-to, var(--latency-good)) 60%); }
.latency-bar.from-warn { background: linear-gradient(to bottom, var(--latency-warn) 40%, var(--latency-to, var(--latency-warn)) 60%); }
.latency-bar.from-slow { background: linear-gradient(to bottom, var(--latency-slow) 40%, var(--latency-to, var(--latency-slow)) 60%); }
.latency-bar.from-critical { background: linear-gradient(to bottom, var(--latency-critical) 40%, var(--latency-to, var(--latency-critical)) 60%); }
.latency-bar.to-none { --latency-to: var(--latency-none); }
.latency-bar.to-good { --latency-to: var(--latency-good); }
.latency-bar.to-warn { --latency-to: var(--latency-warn); }
.latency-bar.to-slow { --latency-to: var(--latency-slow); }
.latency-bar.to-critical { --latency-to: var(--latency-critical); }

.latency-facts {
  display: grid;
  grid-template-columns: max-content max-content;
  align-items: baseline;
  gap: 0 8px;
  margin: 0;
  /* 表格基座是 14px，三行明细若沿用会顶高整行；收到 12px 并压紧行距，
     让三行明细仍落在紧凑列表的节奏里。 */
  font-size: 12px;
  line-height: 1.15;
  font-variant-numeric: tabular-nums;
}
.latency-facts dt { color: var(--muted); font-size: 11px; }
.latency-facts dd { margin: 0; font-weight: 550; }
.latency-facts dd.is-good { color: var(--latency-good); }
.latency-facts dd.is-warn { color: var(--latency-warn); }
.latency-facts dd.is-slow { color: var(--latency-slow); }
.latency-facts dd.is-critical { color: var(--latency-critical); }
/* 没有首字时数值落到 `—`：既不染色也不加粗，避免灰色占位符看起来像「正常」档。 */
.latency-facts dd.is-none { color: var(--latency-none); font-weight: 400; }
/* TPS 有值与无值各写一条互斥选择器：空值态若只靠 `.latency-facts dd.is-none`
   的特异性压过 `.latency-rate`，日后调整顺序或加选择器就会静默失效。 */
.latency-rate:not(.is-none) { color: var(--text); }
.latency-rate.is-none { color: var(--latency-none); font-weight: 400; }
/* 单位用次级墨水与字号：数值保持等宽对齐，后缀不参与列宽竞争。
   字重不压到 400，10px 下过轻会读不出来，只靠颜色与字号降档。 */
.latency-unit {
  color: var(--muted);
  font-size: 10px;
  font-weight: 500;
  letter-spacing: .01em;
}
</style>
