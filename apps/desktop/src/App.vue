<script setup lang="ts">
import { listen, type UnlistenFn } from '@tauri-apps/api/event'
import { nextTick, onBeforeUnmount, onMounted, provide, ref, useTemplateRef } from 'vue'
import { client } from './client'
import { errorText, type RuntimeStatus, type Settings } from '@token-plan-gate/ui/client'
import { watchSystemTheme } from '@token-plan-gate/ui/theme'
import type { Filters } from '@token-plan-gate/ui/requests'
import { requestScrollContainer } from '@token-plan-gate/ui/useRequestDetails'
import BrandLogo from '@token-plan-gate/ui/BrandLogo.vue'
import RequestsPage from '@token-plan-gate/ui/RequestsPage.vue'
import ModelsPage from '@token-plan-gate/ui/ModelsPage.vue'
import GatewaySettings from '@token-plan-gate/ui/GatewaySettings.vue'
import BudgetSettings from '@token-plan-gate/ui/BudgetSettings.vue'
import RetentionSettings from '@token-plan-gate/ui/RetentionSettings.vue'
import DesktopSettings from './DesktopSettings.vue'
import DesktopConnectionPage from './DesktopConnectionPage.vue'
import DesktopUsagePage from './DesktopUsagePage.vue'
import SetupGuide from './SetupGuide.vue'
import WindowControls from './WindowControls.vue'

const pages = [
  { id: 'connect', label: '连接', icon: '◎' }, { id: 'usage', label: '用量', icon: '▥' },
  { id: 'requests', label: '活动', icon: '≡' }, { id: 'models', label: '模型', icon: '◇' },
  { id: 'settings', label: '设置', icon: '⚙' },
]
const page = ref('connect')
const runtime = ref<RuntimeStatus>()
const hasEnabledModels = ref(false)
const configured = ref<boolean>()
const updating = ref(false)
const runtimeError = ref('')
const showGuide = ref(false)
const guideReady = ref(false)
const workspaceScroll = useTemplateRef<HTMLElement>('workspaceScroll')
const scrollingWorkspace = ref(false)
const nearScrollEdge = ref(false)
provide(requestScrollContainer, workspaceScroll)
const filters = ref<Partial<Filters>>({})
let unlisten: UnlistenFn | undefined
let timer: number | undefined
let scrollbarTimer: number | undefined

function preventBrowserReload(event: KeyboardEvent) {
  if (event.ctrlKey && !event.altKey && !event.shiftKey && !event.metaKey && event.key.toLowerCase() === 'r') {
    event.preventDefault()
  }
}

function revealWorkspaceScrollbar() {
  scrollingWorkspace.value = true
  window.clearTimeout(scrollbarTimer)
  scrollbarTimer = window.setTimeout(() => { scrollingWorkspace.value = false }, 900)
}

function inspectScrollEdge(event: PointerEvent) {
  if (event.pointerType === 'touch' || !workspaceScroll.value) return
  const { right } = workspaceScroll.value.getBoundingClientRect()
  nearScrollEdge.value = right - event.clientX <= 24
}

async function navigate(id: string, target?: string) {
  page.value = id
  await nextTick()
  if (target) document.getElementById(target)?.scrollIntoView()
  else workspaceScroll.value?.scrollTo(0, 0)
  if (id === 'connect') void refreshConnection()
}
async function refreshConnection() {
  const [status, available, gateway] = await Promise.allSettled([
    client.request<RuntimeStatus>('/admin/runtime'),
    client.request<Settings<{ allowlist?: string[]; allowed?: string[]; model_allowlist?: string[] }>>('/admin/settings/models'),
    client.request<Settings<{ upstream?: { api_key_set?: boolean } }>>('/admin/settings/gateway'),
  ])
  if (status.status === 'fulfilled') {
    runtime.value = status.value
    runtimeError.value = status.value.error || ''
  } else runtimeError.value = errorText(status.reason)
  if (available.status === 'fulfilled') {
    const value = available.value.value
    const enabled = value.allowlist ?? value.allowed ?? value.model_allowlist ?? []
    hasEnabledModels.value = enabled.length > 0
  }
  if (gateway.status === 'fulfilled') configured.value = gateway.value.value.upstream?.api_key_set
}

async function changeRuntime() {
  updating.value = true
  try {
    runtime.value = await client.request<RuntimeStatus>('/admin/runtime', runtime.value?.running ? 'DELETE' : 'POST')
    runtimeError.value = runtime.value.error || ''
  } catch (error) { runtimeError.value = errorText(error) }
  finally { updating.value = false }
}

function openRequests(next: Partial<Filters> = {}) {
  filters.value = next
  void navigate('requests')
}

async function readGuide() {
  try {
    showGuide.value = (await client.request<{ pending: boolean }>('/admin/onboarding')).pending
  } finally {
    guideReady.value = true
    if (!showGuide.value) void refreshConnection()
  }
}

function closeGuide() {
  showGuide.value = false
  void navigate('connect')
}

onMounted(async () => {
  watchSystemTheme()
  window.addEventListener('keydown', preventBrowserReload, true)
  void readGuide().catch(() => undefined)
  timer = window.setInterval(() => {
    if (guideReady.value && !showGuide.value && page.value === 'connect' && !document.hidden) void refreshConnection()
  }, 15_000)
  unlisten = await listen<RuntimeStatus>('gateway-status', (event) => {
    runtime.value = event.payload
    runtimeError.value = event.payload.error || ''
  }).catch(() => undefined)
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', preventBrowserReload, true)
  unlisten?.()
  window.clearInterval(timer)
  window.clearTimeout(scrollbarTimer)
})
</script>

<template>
  <div class="desktop-app">
    <header class="app-header" data-tauri-drag-region>
      <button v-if="guideReady && !showGuide" class="brand bare" @click="navigate('connect')"><BrandLogo /></button>
      <span v-else class="brand"><BrandLogo /></span>
      <WindowControls />
    </header>
    <SetupGuide v-if="showGuide" @close="closeGuide" />
    <main
      v-else-if="guideReady"
      ref="workspaceScroll"
      class="workspace-scroll"
      :class="{ 'show-scrollbar': scrollingWorkspace || nearScrollEdge }"
      tabindex="0"
      aria-label="页面内容"
      @scroll.passive="revealWorkspaceScrollbar"
      @pointermove.passive="inspectScrollEdge"
      @pointerleave="nearScrollEdge = false"
    >
      <div class="workspace">
        <DesktopConnectionPage
          v-if="page === 'connect'"
          :runtime="runtime"
          :configured="configured"
          :has-enabled-models="hasEnabledModels"
          :updating="updating"
          :runtime-error="runtimeError"
          @change="changeRuntime"
          @navigate="navigate"
        />
        <RequestsPage v-else-if="page === 'requests'" title="活动记录" :initial="filters" desktop />
        <DesktopUsagePage v-else-if="page === 'usage'" @requests="openRequests" />
        <ModelsPage v-else-if="page === 'models'" />
        <template v-else>
          <GatewaySettings desktop /><BudgetSettings desktop /><RetentionSettings /><DesktopSettings />
        </template>
      </div>
    </main>
    <nav v-if="guideReady && !showGuide" class="dock" aria-label="桌面导航">
      <button v-for="item in pages" :key="item.id" :aria-current="page === item.id ? 'page' : undefined" @click="item.id === 'requests' ? openRequests() : navigate(item.id)"><span aria-hidden="true">{{ item.icon }}</span>{{ item.label }}</button>
    </nav>
  </div>
</template>
