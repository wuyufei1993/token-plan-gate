<script setup lang="ts">
import { useTemplateRef, watch } from 'vue'
import { count, duration, money, timeLabel } from './client'
import { stateLabel, type RequestRow } from './requests'

const props = defineProps<{ rows: RequestRow[]; busy?: boolean }>()
const emit = defineEmits<{ select: [id: string, trigger: HTMLButtonElement] }>()
const compactTokens = new Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 1 })
const scroll = useTemplateRef<HTMLElement>('scroll')

watch(() => props.rows, () => scroll.value?.scrollTo({ top: 0 }), { flush: 'post' })

function uncachedInputCount(row: RequestRow) {
  if (row.input_tokens == null) return count(row.input_tokens)
  return count(Math.max(0, row.input_tokens - (row.cached_tokens ?? 0)))
}

function tokenBreakdown(row: RequestRow) {
  return `未缓存输入 ${uncachedInputCount(row)} · 输出 ${count(row.output_tokens)} · 缓存命中 ${count(row.cached_tokens)}`
}

function select(id: string, event: MouseEvent) {
  if (event.currentTarget instanceof HTMLButtonElement) emit('select', id, event.currentTarget)
}
</script>

<template>
  <div ref="scroll" class="table-scroll list-scroll" role="region" aria-label="请求列表" tabindex="0">
    <table class="request-table">
      <thead>
        <tr><th>时间</th><th>模型</th><th>来源 IP</th><th>类型</th><th>Token</th><th>消耗</th><th>性能</th><th>状态</th><th>操作</th></tr>
      </thead>
      <tbody>
        <tr v-for="row in rows" :key="row.request_id">
          <td class="mono">{{ timeLabel(row.time) }}</td>
          <td class="mono">{{ row.model || '—' }}</td>
          <td class="mono">{{ row.client_ip || '—' }}</td>
          <td>{{ row.stream == null ? '—' : row.stream ? '流式' : '普通' }}</td>
          <td class="mono">
            <div class="request-tokens" role="img" :aria-label="tokenBreakdown(row)" :title="tokenBreakdown(row)">
              <div class="token-io" aria-hidden="true">
                <span class="token-count"><span class="token-input-arrow">↓</span>{{ uncachedInputCount(row) }}</span>
                <span class="token-count"><span class="token-output-arrow">↑</span>{{ count(row.output_tokens) }}</span>
              </div>
              <span class="token-count token-cache" :class="{ 'token-cache-empty': row.cached_tokens == null || row.cached_tokens === 0 }" aria-hidden="true">
                <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.25" focusable="false">
                  <rect x="1.5" y="2" width="13" height="3.5" rx="1" />
                  <path d="M3 5.5V12a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1V5.5M6 8.5h4" />
                </svg>
                {{ row.cached_tokens == null ? count(row.cached_tokens) : compactTokens.format(row.cached_tokens) }}
              </span>
            </div>
          </td>
          <td class="mono" :title="money(row.yuan, 8)">{{ money(row.yuan) }}</td>
          <td class="mono">{{ duration(row.first_token_ms) }}<small>总计 {{ duration(row.duration_ms) }}</small></td>
          <td><span class="state" :class="{ success: row.status === 'completed' }">{{ stateLabel(row.status) }}</span><small class="mono">{{ row.http_status ?? '—' }}</small></td>
          <td><button type="button" class="link-button" @click="select(row.request_id, $event)">详情</button></td>
        </tr>
        <tr v-if="!rows.length"><td colspan="9" class="empty">{{ busy ? '正在读取请求…' : '没有符合条件的请求' }}</td></tr>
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
</style>
