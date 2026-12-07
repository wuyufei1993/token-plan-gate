<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, provide, ref, useTemplateRef } from 'vue'
import { client, sessionExpired, type Session } from './client'
import { errorText, money, timeLabel } from '@token-plan-gate/ui/client'
import type { Filters } from '@token-plan-gate/ui/requests'
import { requestScrollContainer } from '@token-plan-gate/ui/useRequestDetails'
import BrandLogo from '@token-plan-gate/ui/BrandLogo.vue'
import RequestsPage from '@token-plan-gate/ui/RequestsPage.vue'
import ModelsPage from '@token-plan-gate/ui/ModelsPage.vue'
import UsagePage from '@token-plan-gate/ui/UsagePage.vue'
import GatewaySettings from '@token-plan-gate/ui/GatewaySettings.vue'
import BudgetSettings from '@token-plan-gate/ui/BudgetSettings.vue'
import RetentionSettings from '@token-plan-gate/ui/RetentionSettings.vue'
import SyncPage from './SyncPage.vue'

const modelCatalog = '/model-catalog'
const sections = [
  { path: '/', label: '周期账单' },
  { path: '/requests', label: '请求流水' },
  { path: modelCatalog, label: '模型目录' },
  { path: '/settings', label: '网关设置' },
]
const settingsTabs = [
  { id: 'upstream', label: '上游' },
  { id: 'access', label: '客户端接入' },
  { id: 'budget', label: '预算与周期' },
  { id: 'retention', label: '记录存储' },
  { id: 'sub2api', label: '额度同步' },
] as const
type SettingsTab = typeof settingsTabs[number]['id']
const page = ref('/')
const settingsTab = ref<SettingsTab>('upstream')
const requestFilters = ref<Partial<Filters>>({})
const openPrices = ref(false)
const authenticated = ref(false)
const checking = ref(true)
const busy = ref(false)
const password = ref('')
const loginError = ref('')
const sync = ref<{ quota?: { remaining_yuan?: number; remaining_cny?: number; updated_at?: number }; updated_at?: string; ok?: boolean }>()
const workspaceScroll = useTemplateRef<HTMLElement>('workspaceScroll')
provide(requestScrollContainer, workspaceScroll)
let timer: number | undefined

function navigate(url: string, replace = false) {
  if (replace) window.history.replaceState(null, '', url)
  else window.history.pushState(null, '', url)
  locationChanged()
}

function legacyDestination() {
  if (window.location.pathname === '/' && window.location.hash === '#history') return '/requests'
  const routes: Record<string, string> = { '/billing': '/', '/usage': '/', '/activity': '/requests', '/gateway': '/settings', '/sync': '/settings#sub2api' }
  if (Object.hasOwn(routes, window.location.pathname)) return routes[window.location.pathname]
  if (window.location.pathname === '/settings') {
    if (window.location.hash === '#models') return modelCatalog
    if (window.location.hash === '#pricing') return modelCatalog + '#pricing'
    if (window.location.hash === '#gateway') return '/settings#upstream'
  }
}

function locationChanged() {
  const destination = legacyDestination()
  if (destination) {
    navigate(destination, true)
    return
  }
  page.value = sections.some(section => section.path === window.location.pathname) ? window.location.pathname : '/'
  settingsTab.value = settingsTabs.find(tab => '#' + tab.id === window.location.hash)?.id ?? 'upstream'
  openPrices.value = page.value === modelCatalog && window.location.hash === '#pricing'
  const params = new URLSearchParams(window.location.search)
  requestFilters.value = Object.fromEntries(['model', 'start_date', 'end_date', 'client_ip', 'type'].filter(name => params.has(name)).map(name => [name, params.get(name)]))
  const section = sections.find(item => item.path === page.value)
  document.title = 'TokenPlanGate · ' + (section?.label ?? '管理')
  void nextTick(() => workspaceScroll.value?.scrollTo(0, 0))
}

function selectSettingsTab(tab: SettingsTab) {
  if (tab !== settingsTab.value) navigate('/settings#' + tab)
}

function moveSettingsTab(event: KeyboardEvent, index: number) {
  const last = settingsTabs.length - 1
  const next = {
    ArrowLeft: index === 0 ? last : index - 1,
    ArrowRight: index === last ? 0 : index + 1,
    Home: 0,
    End: last,
  }[event.key]
  if (next === undefined) return
  event.preventDefault()
  const tab = settingsTabs[next].id
  selectSettingsTab(tab)
  document.getElementById('tab-' + tab)?.focus()
}

function openRequests(filters: Partial<Filters>) {
  navigate('/requests?' + new URLSearchParams(filters as Record<string, string>))
}

async function readSession() {
  try {
    authenticated.value = (await client.request<Session>('/admin/session')).authenticated
    if (authenticated.value) {
      locationChanged()
      void readSync()
    }
  } catch (error) {
    loginError.value = errorText(error)
  } finally { checking.value = false }
}

async function login() {
  busy.value = true
  loginError.value = ''
  try {
    authenticated.value = (await client.request<Session>('/admin/login', 'POST', { password: password.value })).authenticated
    if (authenticated.value) {
      password.value = ''
      locationChanged()
      void readSync()
    }
  } catch (error) { loginError.value = errorText(error) }
  finally { busy.value = false }
}
function expire() {
  authenticated.value = false
  sync.value = undefined
}
async function readSync() {
  if (!authenticated.value || document.hidden || page.value !== '/') return
  try {
    const data = await client.request<{ value: { enabled?: boolean }; status?: typeof sync.value }>('/admin/settings/sub2api')
    sync.value = data.value.enabled ? data.status : undefined
  } catch { /* Preserve the last quota reading. */ }
}

onMounted(() => {
  void readSession()
  timer = window.setInterval(readSync, 30_000)
  window.addEventListener('popstate', locationChanged)
  sessionExpired.addEventListener('expired', expire)
})
onBeforeUnmount(() => {
  window.clearInterval(timer)
  window.removeEventListener('popstate', locationChanged)
  sessionExpired.removeEventListener('expired', expire)
})
</script>

<template>
  <header class="app-header">
    <a href="/" class="brand" @click.prevent="navigate('/')"><BrandLogo /></a>
    <nav v-if="authenticated" class="top-nav" aria-label="服务器导航">
      <a v-for="section in sections" :key="section.path" :href="section.path" :aria-current="page === section.path ? 'page' : undefined" @click.prevent="navigate(section.path)">{{ section.label }}</a>
    </nav>
  </header>
  <main ref="workspaceScroll" class="workspace-scroll" tabindex="0" aria-label="页面内容">
    <div class="workspace" :class="{ 'usage-workspace': authenticated && page === '/', 'settings-workspace': authenticated && page === '/settings' }">
      <p v-if="checking" class="empty" role="status">正在检查管理会话…</p>
      <form v-else-if="!authenticated" class="panel login form-stack" @submit.prevent="login">
        <h1>管理员登录</h1>
        <label>管理员密码<input v-model="password" type="password" autocomplete="current-password" required /></label>
        <p v-if="loginError" class="error" role="alert">{{ loginError }}</p>
        <button class="primary" :disabled="busy">{{ busy ? '登录中…' : '登录' }}</button>
      </form>
      <template v-else>
        <UsagePage v-if="page === '/'" title="周期账单" @requests="openRequests">
          <template #balance><div v-if="sync?.quota" class="bill-balance"><span>Sub2API 账号剩余 <strong class="mono">{{ money(sync.quota.remaining_cny ?? sync.quota.remaining_yuan) }}</strong></span><small v-if="sync.quota.updated_at || sync.updated_at">{{ sync.ok === false ? '上次成功同步' : '同步于' }} {{ sync.quota.updated_at ? new Date(sync.quota.updated_at * 1000).toLocaleString('zh-CN') : timeLabel(sync.updated_at) }}</small></div></template>
        </UsagePage>
        <RequestsPage v-else-if="page === '/requests'" title="请求流水" :initial="requestFilters" />
        <ModelsPage v-else-if="page === modelCatalog" :open-prices="openPrices" web-catalog />
        <template v-else>
          <div class="settings-tabs" role="tablist" aria-label="网关设置">
            <button v-for="(tab, index) in settingsTabs" :id="'tab-' + tab.id" :key="tab.id" type="button" role="tab"
              :aria-controls="tab.id" :aria-selected="settingsTab === tab.id" :tabindex="settingsTab === tab.id ? 0 : -1"
              @click="selectSettingsTab(tab.id)" @keydown="moveSettingsTab($event, index)">{{ tab.label }}</button>
          </div>
          <GatewaySettings :selected-tab="settingsTab" />
          <BudgetSettings v-show="settingsTab === 'budget'" role="tabpanel" aria-labelledby="tab-budget" />
          <RetentionSettings v-show="settingsTab === 'retention'" role="tabpanel" aria-labelledby="tab-retention" />
          <div v-show="settingsTab === 'sub2api'" id="sub2api" class="workspace-stack" role="tabpanel" aria-labelledby="tab-sub2api">
            <SyncPage v-if="settingsTab === 'sub2api'" />
          </div>
        </template>
      </template>
    </div>
  </main>
</template>

<style src="./workspace.css"></style>
