<script setup lang="ts">
import { invoke } from '@tauri-apps/api/core'
import type { UnlistenFn } from '@tauri-apps/api/event'
import { getCurrentWindow } from '@tauri-apps/api/window'
import { count, money, timeLabel } from '@token-plan-gate/ui/client'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import BrandLogo from '@token-plan-gate/ui/BrandLogo.vue'

type GatewayStatus = 'running' | 'stopped' | 'failed' | 'updating'
interface Usage {
  reset_at: string
  budget_yuan: number
  consumed_yuan: number
  remaining_yuan: number
  remaining_percent: number
  request_count: number
}
interface Snapshot {
  gateway: { status: GatewayStatus; address?: string }
  usage: Usage | null
}

const gatewayLabels: Record<GatewayStatus, string> = {
  running: '网关运行中',
  stopped: '网关已停止',
  failed: '网关启动失败',
  updating: '网关状态更新中',
}
const snapshot = ref<Snapshot>()
const loading = ref(true)
const actionFailed = ref(false)
const gateway = computed(() => snapshot.value?.gateway)
const usage = computed(() => snapshot.value?.usage)
const remaining = computed(() => Math.min(100, Math.max(0, usage.value?.remaining_percent ?? 0)))
const negative = computed(() => (usage.value?.remaining_yuan ?? 0) < 0)

let refreshing = false
let unlisten: UnlistenFn | undefined

async function refresh() {
  if (refreshing) return
  refreshing = true
  actionFailed.value = false
  try {
    snapshot.value = await invoke<Snapshot>('tray_snapshot')
  } catch {
    snapshot.value = undefined
  } finally {
    refreshing = false
    loading.value = false
  }
}

async function openMain() {
  try {
    await invoke('tray_open_main')
  } catch {
    actionFailed.value = true
  }
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') void getCurrentWindow().hide()
}

onMounted(() => {
  void getCurrentWindow().onFocusChanged(({ payload: focused }) => {
    if (focused) void refresh()
  }).then(stop => { unlisten = stop }).catch(() => {
    window.addEventListener('focus', refresh)
  })
  window.addEventListener('keydown', onKeydown)
  void refresh()
})
onBeforeUnmount(() => {
  unlisten?.()
  window.removeEventListener('focus', refresh)
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <main class="tray-summary">
    <header class="tray-header">
      <h1 class="brand"><BrandLogo /></h1>
    </header>

    <div class="tray-gateway" :data-state="gateway?.status">
      <span class="tray-status">
        {{ gateway ? gatewayLabels[gateway.status] : loading ? '正在读取网关状态' : '网关状态暂不可用' }}
      </span>
      <span v-if="gateway?.address" class="tray-address" :title="gateway.address">{{ gateway.address }}</span>
    </div>

    <section class="tray-usage" aria-labelledby="tray-balance">
      <div class="tray-balance">
        <div class="tray-balance-copy">
          <h2 id="tray-balance">本地剩余预算</h2>
          <strong class="tray-amount" :class="{ 'tray-over-budget': negative }">{{ money(usage?.remaining_yuan) }}</strong>
        </div>
        <span v-if="usage" class="tray-limit">总预算 {{ money(usage.budget_yuan) }}</span>
      </div>
      <meter
        v-if="usage && usage.budget_yuan > 0"
        class="tray-meter"
        min="0"
        max="100"
        :value="remaining"
        aria-labelledby="tray-balance"
        :aria-valuetext="money(usage.remaining_yuan)"
      />
      <p v-else-if="!usage" class="tray-placeholder" role="status">
        {{ loading ? '正在读取本周期用量…' : '本周期用量暂不可用' }}
      </p>
      <dl class="tray-metrics">
        <div><dt>本周期消耗</dt><dd>{{ money(usage?.consumed_yuan) }}</dd></div>
        <div><dt>本周期请求</dt><dd>{{ count(usage?.request_count) }}<small v-if="usage"> 次</small></dd></div>
      </dl>
    </section>

    <footer class="tray-footer">
      <div v-if="actionFailed" class="tray-feedback" role="alert">暂时无法打开主窗口</div>
      <div v-else-if="usage" class="tray-reset" :title="timeLabel(usage.reset_at)">
        <span>下次重置</span>
        <time :datetime="usage.reset_at">{{ timeLabel(usage.reset_at).slice(0, 16) }}</time>
      </div>
      <button type="button" class="tray-open" @click="openMain">
        打开主窗口 <span aria-hidden="true">↗</span>
      </button>
    </footer>
  </main>
</template>

<style scoped>
.tray-summary {
  display: flex;
  flex-direction: column;
  min-height: 100dvh;
  background: var(--panel);
  border: 1px solid var(--line);
  font-size: 13px;
}

.tray-header,
.tray-gateway,
.tray-usage,
.tray-footer {
  padding-inline: 16px;
}

.tray-header {
  display: flex;
  align-items: center;
  min-height: 49px;
}

.tray-header .brand {
  gap: 8px;
  font-size: 16px;
}

.tray-header :deep(.brand-mark) {
  width: 22px;
  height: 22px;
}

.tray-gateway {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 37px;
  border-block: 1px solid var(--line);
  background: var(--panel-alt);
  color: var(--muted);
}

.tray-status {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-shrink: 0;
  font-weight: 600;
}

.tray-status::before {
  content: '';
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: currentColor;
}

[data-state='running'] .tray-status { color: var(--success); }
[data-state='failed'] .tray-status { color: var(--error); }
[data-state='updating'] .tray-status { color: var(--notice); }

.tray-address {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font: 11px var(--mono);
}

.tray-usage {
  flex: 1;
  padding-block: 15px 13px;
}

.tray-balance {
  display: flex;
  align-items: end;
  justify-content: space-between;
  gap: 4px 12px;
  flex-wrap: wrap;
}

.tray-balance h2 {
  color: var(--muted);
  font-size: 12px;
  font-weight: 600;
}

.tray-amount,
.tray-metrics dd,
.tray-reset time {
  font-variant-numeric: tabular-nums;
}

.tray-amount {
  display: block;
  color: var(--text);
  font-size: clamp(24px, 9vw, 32px);
  line-height: 1.25;
  font-weight: 720;
  overflow-wrap: anywhere;
}

.tray-over-budget { color: var(--error); }
.tray-limit { color: var(--muted); font-size: 12px; padding-bottom: 4px; }

.tray-meter {
  display: block;
  width: 100%;
  height: 6px;
  margin-top: 9px;
  appearance: none;
}

.tray-meter::-webkit-meter-bar {
  background: var(--line);
  border: 0;
}

.tray-meter::-webkit-meter-optimum-value { background: var(--brand); }
.tray-placeholder { margin-top: 5px; color: var(--muted); font-size: 12px; }

.tray-metrics {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  margin-top: 14px;
}

.tray-metrics dt,
.tray-reset {
  color: var(--muted);
  font-size: 12px;
}

.tray-metrics dd {
  margin: 2px 0 0;
  font-size: 17px;
  font-weight: 650;
  overflow-wrap: anywhere;
}

.tray-metrics dd small { font-size: 12px; font-weight: 400; }

.tray-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  min-height: 55px;
  border-top: 1px solid var(--line);
}

.tray-reset { display: grid; gap: 2px; }
.tray-reset time { color: var(--text); }
.tray-feedback { color: var(--error); font-size: 12px; }

.tray-open {
  gap: 7px;
  margin-inline-start: auto;
  min-height: 32px;
  padding: 4px 9px;
  color: var(--brand);
  background: var(--panel-alt);
  font-weight: 600;
  transition: background-color .15s, border-color .15s;
}

.tray-open:hover { background: var(--hero); }

@media (prefers-reduced-motion: reduce) {
  .tray-open { transition: none; }
}
</style>
