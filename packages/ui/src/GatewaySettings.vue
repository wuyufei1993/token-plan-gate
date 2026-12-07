<script setup lang="ts">
import { computed, inject, onMounted, reactive, ref, useId } from 'vue'
import AccessPanel from './AccessPanel.vue'
import SettingsNotice from './SettingsNotice.vue'
import { adminClient, errorText, type RuntimeStatus, type Settings } from './client'
import { useSettings } from './useSettings'

interface Gateway {
  listen?: { host: string; port: number }
  upstream: {
    base_url: string
    timeout_seconds: number
    extra_body: Record<string, unknown>
    api_key_set?: boolean
    api_key?: string
    clear_api_key?: boolean
  }
  rotate_key?: boolean
}

const props = defineProps<{ desktop?: boolean; selectedTab?: string }>()
const api = inject(adminClient)!
const settings = useSettings<Partial<Gateway>>('gateway')
const { busy, feedback, conflict, latest } = settings
const upstream = reactive({ base_url: '', timeout_seconds: 300, extra: '{}', api_key: '', clear: false, configured: false })
const listen = reactive({ host: props.desktop ? '127.0.0.1' : '0.0.0.0', port: 8300 })
const listenHostHint = useId()
const selected = ref<string[]>([])
const address = ref('')
const runtimeError = ref('')
const upstreamStatus = ref('')
const probing = ref(false)
const activeForm = ref<'upstream' | 'listen' | 'access'>('upstream')
const advancedSettings = ref<HTMLElement>()

async function load() {
  const gateway = await settings.load()
  if (gateway) setValues(gateway)
  const [runtime, models] = await Promise.allSettled([
    api.request<RuntimeStatus>('/admin/runtime'),
    props.desktop ? undefined : api.request<Settings<{ allowlist?: string[]; allowed?: string[]; model_allowlist?: string[]; model_map?: Record<string, string> }>>('/admin/settings/models'),
  ])
  if (runtime.status === 'fulfilled') {
    address.value = runtime.value.address
    runtimeError.value = runtime.value.error ?? ''
  }
  if (models.status === 'fulfilled' && models.value) {
    const value = models.value.value
    const available = value.allowlist ?? value.allowed ?? value.model_allowlist ?? []
    selected.value = [...available, ...Object.entries(value.model_map ?? {}).filter(([, model]) => available.includes(model)).map(([alias]) => alias)]
  }
}

function setValues(gateway: Partial<Gateway>) {
  const value = gateway.upstream
  if (!value) return
  if (gateway.listen) Object.assign(listen, gateway.listen)
  Object.assign(upstream, {
    base_url: value.base_url, timeout_seconds: value.timeout_seconds,
    extra: JSON.stringify(value.extra_body ?? {}, null, 2),
    api_key: '', clear: false, configured: value.api_key_set,
  })
}

const accessAddress = computed(() => {
  return address.value || (listen.host.includes(':') ? '[' + listen.host + ']' : listen.host) + ':' + listen.port
})

async function checkUpstream() {
  probing.value = true
  try {
    await api.request('/admin/models')
    upstreamStatus.value = '上游可达'
  } catch (error) {
    upstreamStatus.value = errorText(error)
  } finally { probing.value = false }
}

function openAdvancedSettings() {
  if (props.desktop) advancedSettings.value?.setAttribute('open', '')
}

async function save(part: 'upstream' | 'listen') {
  activeForm.value = part
  const current = settings.current.value?.value
  if (!current) return
  const value: Partial<Gateway> = {}
  if (part === 'upstream') {
    try {
      const extra = JSON.parse(upstream.extra || '{}')
      if (!extra || typeof extra !== 'object' || Array.isArray(extra)) throw new Error()
      value.upstream = {
        base_url: upstream.base_url, timeout_seconds: upstream.timeout_seconds,
        extra_body: extra,
      }
      if (upstream.clear) {
        value.upstream.api_key = ''
        value.upstream.clear_api_key = true
      } else if (upstream.api_key) value.upstream.api_key = upstream.api_key
    } catch {
      openAdvancedSettings()
      feedback.value = '附加参数必须是 JSON 对象。'
      return
    }
  } else if (props.desktop) value.listen = { ...listen }
  if (await settings.save(value)) {
    const next = settings.current.value?.value
    if (next && part === 'upstream') {
      setValues(next)
      upstreamStatus.value = ''
    }
    const runtime = await api.request<RuntimeStatus>('/admin/runtime').catch(() => undefined)
    if (runtime) {
      address.value = runtime.address
      runtimeError.value = runtime.error ?? ''
    }
  }
}

async function resetGatewayKey() {
  activeForm.value = 'access'
  const saved = await settings.save({ rotate_key: true })
  if (saved) feedback.value = ''
  return saved
}

onMounted(load)
</script>

<template>
  <section v-show="!selectedTab || selectedTab === 'upstream'" id="upstream" class="panel"
    :role="selectedTab ? 'tabpanel' : undefined" :aria-labelledby="selectedTab ? 'tab-upstream' : undefined">
    <form class="form-stack" @submit.prevent="save('upstream')">
      <h2>上游</h2>
      <label>上游 API 根地址<input v-model.trim="upstream.base_url" type="url" required /></label>
      <label>上游 API Key<input v-model.trim="upstream.api_key" type="password" autocomplete="new-password" :disabled="upstream.clear" :placeholder="upstream.configured ? '已设置，留空沿用' : '尚未设置'" /></label>
      <label class="checkbox"><input type="checkbox" v-model="upstream.clear" />保存时清除已设置的 API Key</label>
      <component :is="props.desktop ? 'details' : 'div'" ref="advancedSettings" class="upstream-advanced">
        <summary v-if="props.desktop">高级配置</summary>
        <div class="form-stack">
          <div class="form-grid">
            <label>超时（秒）<input v-model.number="upstream.timeout_seconds" type="number" required min="1" max="3600" @invalid="openAdvancedSettings" /></label>
          </div>
          <label>上游附加参数（JSON）<textarea v-model="upstream.extra" rows="4" spellcheck="false" /><small class="muted">网关会把这里的固定参数合并到每个上游推理请求的 JSON 请求体中。同名字段会被覆盖，模型和流式开关由网关决定。留空或填写 {} 即可按原请求发送。</small></label>
        </div>
      </component>
      <div class="actions"><button class="primary" :disabled="busy || !settings.current.value">保存上游</button><button type="button" :disabled="probing || !upstream.configured" @click="checkUpstream">{{ probing ? '正在测试…' : '测试上游' }}</button><span v-if="upstreamStatus" role="status">{{ upstreamStatus }}</span></div>
      <SettingsNotice v-if="activeForm === 'upstream'" :feedback="feedback" :conflict="conflict" :latest="latest" @reload="settings.refreshRevision()" />
    </form>
  </section>
  <section v-if="props.desktop" id="listen" class="panel">
    <form class="form-stack" @submit.prevent="save('listen')">
      <h2>监听配置</h2>
      <div class="form-grid">
        <label>监听地址<input v-model.trim="listen.host" :aria-describedby="listenHostHint" required /></label>
        <label>端口<input v-model.number="listen.port" type="number" min="1" max="65535" required /></label>
      </div>
      <small :id="listenHostHint"><code>127.0.0.1</code> 仅允许本机访问。需要从其他设备访问时，填 <code>0.0.0.0</code>，并在其他设备上使用这台电脑的 IP 地址和监听端口。</small>
      <div class="actions"><button class="primary" :disabled="busy || !settings.current.value">保存监听</button></div>
      <SettingsNotice v-if="activeForm === 'listen'" :feedback="feedback" :conflict="conflict" :latest="latest" @reload="settings.refreshRevision()" />
    </form>
    <p v-if="runtimeError" class="error" role="alert">{{ runtimeError }}</p>
  </section>
  <AccessPanel v-if="!props.desktop" v-show="!selectedTab || selectedTab === 'access'" id="access" :address="accessAddress" :models="selected"
    :reset-key="resetGatewayKey" :reset-disabled="busy || !settings.current.value"
    :role="selectedTab ? 'tabpanel' : undefined" :aria-labelledby="selectedTab ? 'tab-access' : undefined">
    <SettingsNotice v-if="activeForm === 'access'" :feedback="feedback" :conflict="conflict" :latest="latest" @reload="settings.refreshRevision()" />
  </AccessPanel>
</template>

<style scoped>
.upstream-advanced[open] > summary { margin-bottom: 12px; }
</style>
