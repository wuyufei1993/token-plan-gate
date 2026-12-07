<script setup lang="ts">
import { computed, inject, ref, useId, useTemplateRef, watch } from 'vue'
import CopyButton from './CopyButton.vue'
import { adminClient, clipboard, errorText, type Settings } from './client'

const props = defineProps<{
  address?: string
  models?: string[]
  partialMask?: boolean
  desktop?: boolean
  resetKey?: () => Promise<boolean>
  resetDisabled?: boolean
}>()
const api = inject(adminClient)!
const secret = ref('')
const maskedSecret = ref('')
const error = ref('')
const copyStatus = ref('')
const resetNotice = ref('')
const operation = ref<'reveal' | 'copy' | 'reset'>()
const resetDialog = useTemplateRef<HTMLDialogElement>('resetDialog')
const resetTitle = useId()
const resetDescription = useId()
const integrationHelpId = useId()
const root = computed(() => {
  const value = props.address?.trim() || ''
  return !value || /^https?:\/\//i.test(value) ? value : 'http://' + value
})

async function getKey() {
  const { key } = await api.request<{ key: string }>('/admin/gateway-key')
  return key
}

function maskKey(key: string) {
  if (key.length <= 8) {
    const visible = Math.max(1, Math.floor(key.length / 4))
    return key.slice(0, visible) + '••••' + key.slice(-visible)
  }
  return key.slice(0, 4) + '••••••••' + key.slice(-4)
}

async function loadMaskedKey() {
  const address = props.address
  if (!props.partialMask || !address) return
  try {
    const key = await getKey()
    if (address === props.address) maskedSecret.value = maskKey(key)
  } catch (cause) {
    if (address === props.address) error.value = errorText(cause)
  }
}

async function reveal() {
  error.value = ''
  if (secret.value) {
    secret.value = ''
    return
  }
  operation.value = 'reveal'
  const address = props.address
  try {
    const key = await getKey()
    if (address === props.address) secret.value = key
  } catch (cause) {
    error.value = errorText(cause)
  } finally {
    operation.value = undefined
  }
}

async function copyKey() {
  operation.value = 'copy'
  error.value = ''
  copyStatus.value = ''
  try {
    await clipboard(await getKey())
    copyStatus.value = '已复制'
  } catch {
    error.value = '复制失败'
  } finally {
    operation.value = undefined
  }
}

async function resetKey() {
  operation.value = 'reset'
  resetDialog.value?.close()
  error.value = ''
  copyStatus.value = ''
  resetNotice.value = ''
  try {
    if (props.resetKey) {
      if (!await props.resetKey()) return
    } else {
      const path = '/admin/settings/gateway'
      const { revision } = await api.request<Settings<unknown>>(path)
      await api.request(path, 'PUT', { revision, value: { rotate_key: true } })
    }
    secret.value = ''
    await loadMaskedKey()
    resetNotice.value = '网关 key 已重置，旧 key 已失效。请在客户端更新为新 key。'
  } catch (cause) {
    error.value = errorText(cause)
  } finally {
    operation.value = undefined
  }
}

watch(() => props.address, () => {
  secret.value = ''
  maskedSecret.value = ''
  void loadMaskedKey()
}, { immediate: true })
</script>

<template>
  <section class="panel" :class="{ 'desktop-access': props.desktop }">
    <div class="section-head access-heading">
      <h2>客户端接入</h2>
      <span class="integration-help">
        <button
          type="button"
          class="integration-help-trigger"
          :aria-describedby="integrationHelpId"
          aria-label="查看客户端接入建议"
        >i</button>
        <span :id="integrationHelpId" class="integration-tooltip" role="tooltip">
          <strong>推荐使用 OpenAI Responses API 接入</strong>
          <span><b>支持协议：</b>OpenAI Chat Completions、OpenAI Responses、Anthropic Messages。</span>
          <span>支持这些内置工具的百炼模型可在调用时自动触发工具，无需单独接入。</span>
          <span>联网搜索 <code>web_search</code>、文搜图 <code>web_search_image</code>、图搜图 <code>image_search</code>、网页抓取 <code>web_extractor</code>、代码解释器 <code>code_interpreter</code></span>
        </span>
      </span>
    </div>
    <div class="copy-row"><span>{{ props.desktop ? 'Base URL' : '网关URL' }}</span><code>{{ root || '—' }}</code><CopyButton v-if="root" :value="root" :label="props.desktop ? '复制' : '复制地址'" :button-title="props.desktop ? '复制网关地址' : undefined" /></div>
    <div class="copy-row" :class="{ 'last-copy-row': !models }">
      <span>{{ props.desktop ? 'API Key' : '网关key' }}</span>
      <code>{{ secret || maskedSecret || '••••••••••••' }}</code>
      <div class="actions" role="group" aria-label="网关key操作">
        <button type="button" :disabled="!!operation || resetDisabled" @click="resetDialog?.showModal()">{{ operation === 'reset' ? '重置中…' : '重置' }}</button>
        <button type="button" :disabled="!!operation" @click="reveal">{{ secret ? '隐藏' : '显示' }}</button>
        <button type="button" :disabled="!!operation" @click="copyKey">复制</button>
      </div>
    </div>
    <p v-if="copyStatus" class="muted" role="status">{{ copyStatus }}</p>
    <p v-if="resetNotice" class="notice" role="status">{{ resetNotice }}</p>
    <div v-if="models" class="copy-row"><span>已启用模型</span><code>{{ models.length ? models.join(' · ') : '尚未启用模型' }}</code></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <slot />
    <dialog ref="resetDialog" class="reset-dialog" :aria-labelledby="resetTitle" :aria-describedby="resetDescription">
      <h2 :id="resetTitle">重置网关 key</h2>
      <p :id="resetDescription">重置后，旧 key 将立即失效，使用旧 key 的客户端需要更新。</p>
      <div class="actions">
        <button type="button" autofocus @click="resetDialog?.close()">取消</button>
        <button type="button" class="primary" @click="resetKey">确认重置</button>
      </div>
    </dialog>
  </section>
</template>

<style scoped>
.last-copy-row { border-bottom: 0; }

.access-heading {
  position: relative;
  justify-content: flex-start;
}

.integration-help {
  display: inline-flex;
}

.integration-help-trigger {
  width: 26px;
  min-height: 26px;
  height: 26px;
  padding: 0;
  border-radius: 50%;
  color: var(--brand);
  border-color: color-mix(in srgb, var(--brand) 45%, var(--line));
  background: var(--panel-alt);
  font-size: 14px;
  font-weight: 700;
  line-height: 1;
}

.integration-tooltip {
  position: absolute;
  z-index: 5;
  top: 100%;
  left: 0;
  display: grid;
  gap: 6px;
  width: min(430px, 100%);
  padding: 12px 14px;
  border: 1px solid color-mix(in srgb, var(--brand) 28%, var(--line));
  border-radius: 8px;
  background: var(--panel-alt);
  color: var(--text);
  box-shadow: 0 10px 24px #0c142530;
  font-size: 12px;
  font-weight: 400;
  line-height: 1.55;
  opacity: 0;
  visibility: hidden;
  overflow-wrap: anywhere;
  transition: opacity 140ms ease, visibility 140ms ease;
}

.integration-tooltip::before {
  content: "";
  position: absolute;
  inset: -5px 0 auto;
  height: 5px;
}

.integration-tooltip strong { font-size: 13px; }
.integration-tooltip code { color: var(--brand); }
.integration-help:hover .integration-tooltip,
.integration-help:focus-within .integration-tooltip {
  opacity: 1;
  visibility: visible;
}

.desktop-access .copy-row {
  grid-template-columns: 82px minmax(0, 1fr) auto;
  gap: 10px;
  margin-top: 12px;
  padding: 6px 10px;
  border: 1px solid var(--line);
  border-radius: 7px;
  background: var(--panel-alt);
}

.desktop-access .copy-row > span { color: var(--muted); font-size: 11px; }
.desktop-access .copy-row code { font-size: 11px; }
.desktop-access .copy-row .actions { gap: 3px; }
.desktop-access .copy-row button {
  min-height: 28px;
  padding: 4px 7px;
  border-color: transparent;
  background: transparent;
  color: var(--muted);
  font-size: 10px;
}
.desktop-access .copy-row button:hover:not(:disabled) { background: var(--hero); color: var(--brand); }
.desktop-access .copy-action { justify-content: flex-end; }
.desktop-access .copy-action > .muted { font-size: 10px; }

.reset-dialog {
  width: min(400px, calc(100% - 32px));
  margin: auto;
  padding: 20px;
  border: 1px solid var(--line);
  border-radius: var(--radius);
  background: var(--panel);
  color: var(--text);
}
.reset-dialog::backdrop { background: #0c142570; }
.reset-dialog p { margin: 12px 0 16px; }
.reset-dialog .actions { justify-content: flex-end; }
</style>
