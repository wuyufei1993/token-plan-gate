<script setup lang="ts">
import { computed, nextTick, onMounted, ref, useId, useTemplateRef, watch } from 'vue'
import AccessPanel from '@token-plan-gate/ui/AccessPanel.vue'
import BudgetSettings from '@token-plan-gate/ui/BudgetSettings.vue'
import ModelsPage from '@token-plan-gate/ui/ModelsPage.vue'
import SettingsNotice from '@token-plan-gate/ui/SettingsNotice.vue'
import { errorText, type RuntimeStatus } from '@token-plan-gate/ui/client'
import { useSettings } from '@token-plan-gate/ui/useSettings'
import { client } from './client'
import DesktopSettings from './DesktopSettings.vue'

const emit = defineEmits<{ close: [] }>()

const steps = [
  { id: 'key', label: '上游密钥', title: '配置上游连接' },
  { id: 'models', label: '模型', title: '启用模型与设置费率' },
  { id: 'budget', label: '预算与周期', title: '设置每月预算与重置时间' },
  { id: 'gateway', label: '网关', title: '启动网关并连接客户端' },
] as const

interface GatewaySettings {
  upstream: {
    base_url: string
    timeout_seconds: number
    extra_body: Record<string, unknown>
    api_key_set?: boolean
    api_key?: string
  }
}

interface ListenSettings {
  listen?: { host: string; port: number }
}

const step = ref(0)
const furthestStep = ref(0)
const activeStep = computed(() => steps[step.value])
const title = useTemplateRef<HTMLHeadingElement>('title')
const content = useTemplateRef<HTMLElement>('content')
const modelPage = useTemplateRef<InstanceType<typeof ModelsPage>>('modelPage')
const budget = useTemplateRef<InstanceType<typeof BudgetSettings>>('budget')
const upstreamForm = useId()
const upstreamFormElement = useTemplateRef<HTMLFormElement>('upstreamFormElement')
const budgetForm = useId()
const gateway = useSettings<GatewaySettings>('gateway')
const { busy: savingUpstream, feedback, conflict, latest } = gateway
const upstream = computed(() => gateway.current.value?.value.upstream)
const baseUrlDraft = ref<string>()
const baseUrl = computed({
  get: () => baseUrlDraft.value ?? upstream.value?.base_url ?? '',
  set: value => { baseUrlDraft.value = value },
})
const apiKey = ref('')
const upstreamChanged = computed(() => !!apiKey.value || baseUrl.value !== (upstream.value?.base_url ?? ''))
const upstreamDraft = computed<GatewaySettings | undefined>(() => {
  if (!upstream.value || !baseUrl.value || (!apiKey.value && !upstream.value.api_key_set)) return
  const { timeout_seconds, extra_body } = upstream.value
  return { upstream: {
    base_url: baseUrl.value,
    timeout_seconds,
    extra_body,
    api_key: apiKey.value || undefined,
  } }
})
const testingUpstream = ref(false)
const upstreamTestPassed = ref(false)
const upstreamTestError = ref('')
const upstreamFormBusy = computed(() => savingUpstream.value || testingUpstream.value || closing.value)
const canTestUpstream = computed(() => !!upstreamDraft.value && !upstreamFormBusy.value && !conflict.value)
watch(upstreamDraft, () => {
  upstreamTestPassed.value = false
  upstreamTestError.value = ''
}, { flush: 'sync' })
const modelsVersion = ref(0)
const listenSettings = useSettings<ListenSettings>('gateway')
const { busy: savingListen, feedback: listenFeedback, conflict: listenConflict } = listenSettings
const listen = computed(() => listenSettings.current.value?.value.listen)
const listenHostHint = useId()
const hostDraft = ref<string>()
const host = computed({
  get: () => hostDraft.value ?? listen.value?.host ?? '',
  set: value => { hostDraft.value = value },
})
const portDraft = ref<number | ''>()
const port = computed({
  get: () => portDraft.value ?? listen.value?.port,
  set: value => { portDraft.value = value },
})
const listenChanged = computed(() => !!listen.value && (host.value !== listen.value.host || port.value !== listen.value.port))
const runtime = ref<RuntimeStatus>()
const runtimeError = ref('')
const readingRuntime = ref(false)
const starting = ref(false)
const closing = ref(false)
const closeError = ref('')

async function goTo(index: number) {
  closeError.value = ''
  step.value = index
  furthestStep.value = Math.max(furthestStep.value, index)
  await nextTick()
  content.value?.scrollTo(0, 0)
  title.value?.focus({ preventScroll: true })
}

async function testUpstream() {
  const value = upstreamDraft.value
  if (!value || !canTestUpstream.value || !upstreamFormElement.value?.reportValidity()) return
  testingUpstream.value = true
  upstreamTestPassed.value = false
  upstreamTestError.value = ''
  try {
    await client.request('/admin/onboarding/test-upstream', 'POST', value)
    upstreamTestPassed.value = value === upstreamDraft.value
  } catch (error) {
    if (value === upstreamDraft.value) upstreamTestError.value = errorText(error)
  } finally {
    testingUpstream.value = false
  }
}

async function saveUpstream() {
  const value = upstreamDraft.value
  if (!value || !canTestUpstream.value || !upstreamTestPassed.value) return
  if (upstreamChanged.value) {
    if (!await gateway.save(value)) return
    baseUrlDraft.value = undefined
    apiKey.value = ''
    upstreamTestPassed.value = true
    modelsVersion.value++
  }
  if (upstream.value?.api_key_set) await goTo(1)
}

function budgetSaved() {
  if (activeStep.value.id !== 'budget' || closing.value) return
  void goTo(3)
  void listenSettings.load()
  void readRuntime()
}

async function readRuntime() {
  readingRuntime.value = true
  try {
    runtime.value = await client.request<RuntimeStatus>('/admin/runtime')
    runtimeError.value = runtime.value.error || ''
  } catch (error) {
    runtimeError.value = errorText(error)
  } finally {
    readingRuntime.value = false
  }
}

async function startGateway() {
  const savedListen = listen.value
  const nextHost = host.value
  const nextPort = port.value
  if (readingRuntime.value || starting.value || savingListen.value || closing.value ||
    !savedListen || !nextHost || typeof nextPort !== 'number' || !Number.isInteger(nextPort) || nextPort < 1 || nextPort > 65535) return

  starting.value = true
  runtimeError.value = ''
  try {
    if (listenChanged.value) {
      if (!await listenSettings.save({ listen: { host: nextHost, port: nextPort } })) return
      hostDraft.value = undefined
      portDraft.value = undefined
    }
    runtime.value = await client.request<RuntimeStatus>('/admin/runtime', 'POST')
    runtimeError.value = runtime.value.error || ''
  } catch (error) {
    runtimeError.value = errorText(error)
  } finally {
    starting.value = false
  }
}

async function closeGuide() {
  closing.value = true
  closeError.value = ''
  try {
    await client.request('/admin/onboarding/finish', 'POST')
    emit('close')
  } catch (error) {
    closeError.value = errorText(error)
    closing.value = false
  }
}

onMounted(() => {
  title.value?.focus({ preventScroll: true })
  void gateway.load()
})
</script>

<template>
  <main class="setup-guide" aria-label="新手引导">
    <ol class="setup-progress" aria-label="引导进度">
      <li
        v-for="(item, index) in steps"
        :key="item.id"
        :aria-current="index === step ? 'step' : undefined"
        :class="{ 'step-done': index < step }"
      >
        <span class="step-number">{{ index + 1 }}</span>{{ item.label }}
      </li>
    </ol>
    <div ref="content" class="setup-content">
      <div class="setup-inner">
        <header>
          <h1 ref="title" tabindex="-1">{{ activeStep.title }}</h1>
          <p v-if="activeStep.id === 'key'" class="subtitle">填写上游 API 地址和对应的 API Key，测试通过后再保存。百炼 Token Plan 专属 Key 以 sk-sp- 开头。</p>
          <p v-else-if="activeStep.id === 'models'" class="subtitle">默认启用所有上游模型。你可以停用不需要的模型，保留至少一个即可继续。点击「编辑配置」可设置调用映射、模型价格、峰谷时段和倍率。</p>
          <p v-else-if="activeStep.id === 'budget'" class="subtitle">
            本地账本按阿里云 Token Plan 的 100 Credits 折合 1 元 API 额度估算。例如，月额度为 20,000 Credits 时填写 200 元。请按百炼控制台的额度和重置时间填写，实际扣减以控制台为准。
          </p>
          <p v-else-if="activeStep.id === 'gateway'" class="subtitle">启动后，将下方的网关 URL 和网关 Key 填入客户端的 API 地址和 API Key。</p>
        </header>

        <form v-if="activeStep.id === 'key'" :id="upstreamForm" ref="upstreamFormElement" class="panel form-stack setup-key" @submit.prevent="saveUpstream">
          <label>上游 API 根地址
            <input v-model.trim="baseUrl" type="url" :disabled="!upstream || upstreamFormBusy" required />
          </label>
          <label>上游 API Key
            <input
              v-model.trim="apiKey"
              type="password"
              autocomplete="new-password"
              :placeholder="upstream?.api_key_set ? '已保存，留空沿用' : '请输入 API Key'"
              :disabled="!upstream || upstreamFormBusy"
              :required="!upstream?.api_key_set"
            />
          </label>
          <div class="actions">
            <button type="button" :disabled="!canTestUpstream" @click="testUpstream">{{ testingUpstream ? '正在测试…' : '测试连接' }}</button>
            <span v-if="upstreamTestPassed" class="state success" role="status">连接测试通过</span>
          </div>
          <p v-if="upstreamTestError" class="error" role="alert">连接测试失败。{{ upstreamTestError }}</p>
          <SettingsNotice :feedback="feedback" :conflict="conflict" :latest="latest" @reload="gateway.refreshRevision()" />
          <button v-if="!upstream && !savingUpstream && feedback" type="button" @click="gateway.load()">重新读取上游配置</button>
        </form>
        <div v-if="furthestStep >= 1" v-show="activeStep.id === 'models'" class="workspace-stack">
          <ModelsPage :key="modelsVersion" ref="modelPage" onboarding />
        </div>
        <BudgetSettings
          v-if="furthestStep >= 2"
          v-show="activeStep.id === 'budget'"
          ref="budget"
          :onboarding-form="budgetForm"
          @saved="budgetSaved"
        />
        <div v-if="activeStep.id === 'gateway'" class="workspace-stack">
          <form class="panel form-stack" aria-label="网关监听" @submit.prevent="startGateway">
            <div class="form-grid">
              <label>监听地址
                <input v-model.trim="host" :aria-describedby="listenHostHint" required
                  :disabled="!listen || savingListen || starting || closing" />
              </label>
              <label>监听端口
                <input v-model.number="port" type="number" min="1" max="65535" step="1" required
                  :disabled="!listen || savingListen || starting || closing" />
              </label>
            </div>
            <small :id="listenHostHint"><code>127.0.0.1</code> 仅允许本机访问。需要从其他设备访问时，填 <code>0.0.0.0</code>，并在其他设备上使用这台电脑的 IP 地址和监听端口。</small>
            <div class="actions">
              <strong role="status">{{ readingRuntime ? '正在读取网关状态…' : runtime?.running ? '网关正在运行' : '网关待启动' }}</strong>
              <button v-if="!runtime?.running || listenChanged" class="primary"
                :disabled="!listen || savingListen || readingRuntime || starting || closing">
                {{ starting ? '处理中…' : runtime?.running ? '保存监听' : runtimeError ? '重试启动' : '启动网关' }}
              </button>
            </div>
            <SettingsNotice :feedback="listenFeedback" :conflict="listenConflict" @reload="listenSettings.refreshRevision()" />
            <button v-if="!listen && !savingListen && listenFeedback" type="button" @click="listenSettings.load()">重新读取监听配置</button>
          </form>
          <p v-if="runtimeError" class="error" role="alert">{{ runtimeError }}</p>
          <DesktopSettings />
          <AccessPanel v-if="runtime?.running" :address="runtime.address" :models="modelPage?.savedModels" partial-mask />
        </div>
      </div>
    </div>
    <footer class="setup-footer">
      <p v-if="closeError" class="error" role="alert">{{ closeError }}</p>
      <div class="setup-actions">
        <button type="button" class="bare" :disabled="closing" @click="closeGuide">跳过引导</button>
        <div class="actions">
          <button v-if="step > 0" type="button" :disabled="closing || readingRuntime || starting" @click="goTo(step - 1)">上一步</button>
          <button v-if="activeStep.id === 'key'" type="submit" :form="upstreamForm" class="primary"
            :disabled="!canTestUpstream || !upstreamTestPassed">
            {{ savingUpstream ? '处理中…' : upstreamChanged ? '保存并继续' : '继续' }}
          </button>
          <button v-else-if="activeStep.id === 'models'" type="button" class="primary"
            :disabled="closing || !modelPage?.canContinue" @click="goTo(2)">继续</button>
          <button v-else-if="activeStep.id === 'budget'" type="submit" :form="budgetForm" class="primary"
            :disabled="closing || !budget?.canSave">保存并继续</button>
          <button v-else-if="activeStep.id === 'gateway'" type="button" class="primary"
            :disabled="closing || starting || readingRuntime || !runtime?.running || listenChanged" @click="closeGuide">完成</button>
        </div>
      </div>
    </footer>
  </main>
</template>

<style scoped>
.setup-guide {
  --setup-gutter: clamp(24px, 5vw, 64px);
  display: grid;
  grid-template-rows: auto minmax(0, 1fr) auto;
  min-height: 0;
}

.setup-progress {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin: 0;
  padding: 14px var(--setup-gutter);
  border-bottom: 1px solid var(--line);
  background: var(--panel);
  list-style: none;
}

.setup-progress li {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--muted);
}

.step-number {
  display: grid;
  width: 25px;
  height: 25px;
  place-items: center;
  border: 1px solid var(--line);
  border-radius: 50%;
  font-variant-numeric: tabular-nums;
}

.setup-progress [aria-current] { color: var(--brand); font-weight: 700; }
.setup-progress [aria-current] .step-number { color: var(--brand-ink); background: var(--brand); border-color: var(--brand); }
.step-done .step-number { color: var(--brand); background: var(--hero); border-color: transparent; }
.setup-content { overflow: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
.setup-inner { max-width: 1180px; margin: auto; padding: 24px var(--setup-gutter); }
.setup-inner > header { margin-bottom: 20px; }
.setup-inner h1:focus { outline: none; }
.setup-inner .subtitle { max-width: 72ch; }
.setup-key { max-width: 560px; }

.setup-footer { padding: 12px var(--setup-gutter); border-top: 1px solid var(--line); background: var(--panel); }
.setup-footer .error { margin-bottom: 8px; }
.setup-actions { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
</style>
