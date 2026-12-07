<script setup lang="ts">
import { computed, inject, nextTick, onMounted, ref, useId, useTemplateRef, watch } from 'vue'
import { adminClient, errorText, query } from './client'
import CopyButton from './CopyButton.vue'
import Inspector from './Inspector.vue'
import RateFields, { type RateRule } from './RateFields.vue'
import { displayOffpeakWindows, displayWindows } from './peakWindows'
import SettingsNotice from './SettingsNotice.vue'
import { useSettings } from './useSettings'

interface Pricing {
  currency: string
  per: number
  models: Record<string, RateRule>
}
interface ModelSettings {
  allowlist?: string[]
  allowed?: string[]
  model_allowlist?: string[]
  model_map: Record<string, string>
  pricing: Pricing
}
interface Reference {
  label?: string
  url?: string
  scope?: string
  note?: string
  rates?: RateRule
}
const props = defineProps<{ openPrices?: boolean; webCatalog?: boolean; onboarding?: boolean }>()
const mappingLabel = computed(() => props.webCatalog ? '别名' : '映射')
const api = inject(adminClient)!
const settings = useSettings<ModelSettings>('models')
const { feedback, busy, conflict, latest } = settings
const pricing = ref<Pricing>()
const allowlist = ref<string[]>([])
const upstream = ref<string[]>([])
const upstreamHealthy = ref(false)
const upstreamError = ref('')
const search = ref('')
const searchInput = ref<HTMLInputElement>()
const modelSearchId = useId()
const catalogSearchId = useId()
const enabledOnly = ref(false)
const modelScroll = useTemplateRef<HTMLElement>('modelScroll')
const inspection = ref('')
const enabledDraft = ref(false)
const draft = ref<RateRule>({})
const removeRate = ref(false)
const aliasDraft = ref<string[]>([])
const aliasError = ref('')
const reference = ref<Reference>()
const referenceUnit = ref<number>()
const referenceDate = ref('')
const referenceStatus = ref('')
const aliases = ref<[string, string][]>([])
const priceSearch = ref('')
const catalogSearch = ref('')
const catalog = ref<{ id: string; label?: string; url?: string; note?: string }[]>([])
const refreshBusy = ref(false)
const missing = ref<string[]>([])
const changed = ref(false)
let onboardingDefaultsPending = props.onboarding === true
const mode = ref<'models' | 'prices' | 'aliases'>('models')
const enabledIDs = computed(() => new Set(allowlist.value))
const upstreamIDs = computed(() => new Set(upstream.value))
const modelIDs = computed(() => [...new Set([...upstream.value, ...allowlist.value])].sort())
const aliasesByModel = computed(() => {
  const byModel = new Map<string, string[]>()
  for (const [alias, model] of aliases.value) {
    if (!alias) continue
    const names = byModel.get(model) ?? []
    names.push(alias)
    byModel.set(model, names)
  }
  return byModel
})
const visible = computed(() => {
  const term = search.value.toLowerCase()
  const ids = enabledOnly.value ? modelIDs.value.filter(id => enabledIDs.value.has(id)) : modelIDs.value
  return ids.filter(id => id.toLowerCase().includes(term) ||
    (props.webCatalog && aliasesByModel.value.get(id)?.some(alias => alias.toLowerCase().includes(term))))
})
const canEnableVisible = computed(() => visible.value.some(id => !enabledIDs.value.has(id) && upstreamIDs.value.has(id)))
const canDisableVisible = computed(() => visible.value.some(id => enabledIDs.value.has(id)))
const canToggleDraft = computed(() => enabledIDs.value.has(inspection.value) || upstreamIDs.value.has(inspection.value))
const priceModelIDs = computed(() => [...new Set([...modelIDs.value, ...Object.keys(pricing.value?.models ?? {})])]
  .filter(id => !id.includes('*') && id.toLowerCase().includes(priceSearch.value.toLowerCase())).sort())
const initialValue = (value: ModelSettings) => value.allowlist ?? value.allowed ?? value.model_allowlist ?? []
const savedModels = computed(() => {
  const value = settings.current.value?.value
  if (!value) return []
  const enabled = initialValue(value)
  const enabledAliases = Object.entries(value.model_map ?? {})
    .filter(([, model]) => enabled.includes(model)).map(([alias]) => alias)
  return [...enabled, ...enabledAliases]
})
const canContinue = computed(() => upstreamHealthy.value && !refreshBusy.value
  && savedModels.value.length > 0 && !changed.value && !busy.value)
defineExpose({ savedModels, canContinue })
const copy = <T,>(value: T): T => JSON.parse(JSON.stringify(value))
let referenceRequest = 0
watch(() => props.openPrices, value => { mode.value = value ? 'prices' : 'models' }, { immediate: true })
watch([search, enabledOnly], () => modelScroll.value?.scrollTo({ top: 0 }), { flush: 'post' })
watch(changed, value => {
  if (value && feedback.value === '已保存') feedback.value = ''
})

function install(value: ModelSettings) {
  allowlist.value = [...initialValue(value)]
  if (allowlist.value.length > 0) onboardingDefaultsPending = false
  aliases.value = Object.entries(value.model_map ?? {})
  missing.value = missing.value.filter(id => enabledIDs.value.has(id))
  if (!value.pricing) {
    feedback.value = '未能读取当前费率。请重新加载模型设置。'
    return
  }
  const { currency, per, models } = value.pricing
  pricing.value = { currency, per, models: Object.fromEntries(Object.entries(models ?? {}).filter(([id]) => !id.includes('*'))) }
  changed.value = false
}

async function fetchUpstream(explicit: boolean) {
  refreshBusy.value = true
  try {
    const result = await api.request<{ items?: { id: string }[]; data?: { id: string }[] }>('/admin/models')
    upstream.value = [...new Set((result.items ?? result.data ?? []).map(item => item.id).filter(Boolean))]
    upstreamHealthy.value = true
    upstreamError.value = ''
    missing.value = explicit ? allowlist.value.filter(id => !upstream.value.includes(id)) : []
    if (onboardingDefaultsPending && pricing.value && upstream.value.length > 0) {
      await setEnabled(upstream.value, true)
    }
  } catch (error) {
    upstreamError.value = errorText(error)
    upstreamHealthy.value = false
    missing.value = []
  } finally {
    refreshBusy.value = false
  }
}
onMounted(loadSettings)

async function loadSettings() {
  const value = await settings.load()
  if (value) {
    install(value)
    enabledOnly.value = props.webCatalog && allowlist.value.length > 0
  }
  await fetchUpstream(false)
}

async function reloadDesktopSettings() {
  const value = await (inspection.value ? settings.refreshRevision() : settings.load())
  if (value) install(value)
}

function hasRate(id: string) {
  return Object.hasOwn(pricing.value?.models ?? {}, id)
}

function modelAccess(ids: string[], enabled: boolean, pairs = aliases.value) {
  const selected = new Set(allowlist.value)
  for (const id of ids) {
    if (!enabled) selected.delete(id)
    else if (upstreamIDs.value.has(id)) selected.add(id)
  }
  return {
    list: [...selected],
    pairs: enabled ? pairs : pairs.filter(([, target]) => !enabledIDs.value.has(target) || selected.has(target)),
  }
}

async function setEnabled(ids: string[], enabled: boolean) {
  const { list, pairs } = modelAccess(ids, enabled)
  if (list.length === allowlist.value.length) return true
  if (!props.webCatalog) return save(list, pairs)
  allowlist.value = list
  aliases.value = pairs
  changed.value = true
  return true
}

async function toggleModel(id: string, event: Event) {
  const input = event.target as HTMLInputElement
  const enabled = input.checked
  if (!await setEnabled([id], enabled)) {
    input.checked = enabledIDs.value.has(id)
    return
  }
  if (!enabled && enabledOnly.value) searchInput.value?.focus()
}

async function removeMissing() {
  if (await setEnabled(missing.value, false)) missing.value = []
}

function inspect(id: string) {
  if (!pricing.value) return
  if (!props.webCatalog) feedback.value = ''
  inspection.value = id
  enabledDraft.value = enabledIDs.value.has(id)
  draft.value = hasRate(id) ? copy(pricing.value.models[id]) : {}
  removeRate.value = false
  aliasDraft.value = [...(aliasesByModel.value.get(id) ?? [])]
  aliasError.value = ''
  reference.value = undefined
  referenceUnit.value = undefined
  referenceStatus.value = ''
  referenceDate.value = ''
  referenceRequest++
}

async function loadReference() {
  const model = inspection.value
  const request = ++referenceRequest
  referenceStatus.value = '正在读取参考价…'
  try {
    const result = await api.request<{ items: Record<string, Reference>; per: number; checked_on: string }>(query('/admin/price-catalog', { model }))
    if (request !== referenceRequest) return
    reference.value = result.items?.[model]
    referenceUnit.value = result.per
    referenceDate.value = result.checked_on
    referenceStatus.value = reference.value ? '' : '暂无此模型的参考价'
  } catch (error) {
    if (request === referenceRequest) referenceStatus.value = errorText(error)
  }
}

function fillReference() {
  const rates = reference.value?.rates
  const currentUnit = pricing.value?.per
  const unit = referenceUnit.value
  if (!rates || !unit || !currentUnit) return
  const scale = currentUnit / unit
  const scaled = copy(rates)
  const scaleFields = (row: RateRule) => {
    for (const name of ['input', 'output', 'cache_read'] as const) {
      if (row[name] != null) row[name] *= scale
    }
  }
  scaleFields(scaled)
  scaled.input_tiers?.forEach(scaleFields)
  draft.value = { ...draft.value, ...scaled }
  referenceStatus.value = rates.peak_windows?.length ? '参考价和峰谷规则已填入草稿' : '参考价已填入草稿'
}

async function submitModel() {
  const id = inspection.value
  if (busy.value || !pricing.value || !id) return
  if (enabledDraft.value && !canToggleDraft.value) {
    aliasError.value = '暂时无法启用此模型。'
    return
  }
  let pairs = aliases.value
  if (enabledDraft.value) {
    const names = aliasDraft.value.map(alias => alias.trim()).filter(Boolean)
    const aliasesChanged = JSON.stringify(names) !== JSON.stringify(aliasesByModel.value.get(id) ?? [])
    const enabling = !enabledIDs.value.has(id)
    if (enabling || aliasesChanged) {
      const otherAliases = aliases.value.filter(([, target]) => target !== id)
      const otherNames = otherAliases.map(([alias]) => alias.trim())
      const reserved = new Set([...allowlist.value, id, ...otherNames])
      if ((enabling && otherNames.includes(id)) || new Set(names).size !== names.length || names.some(alias => reserved.has(alias))) {
        aliasError.value = `${props.webCatalog ? '别名' : '映射名称'}必须唯一，且不能与已启用的模型 ID 相同。`
        return
      }
      pairs = [...otherAliases, ...names.map((alias): [string, string] => [alias, id])]
    }
  }

  const accessChanged = enabledDraft.value !== enabledIDs.value.has(id) || pairs !== aliases.value
  const rateChanged = removeRate.value
    ? hasRate(id)
    : JSON.stringify(draft.value) !== JSON.stringify(hasRate(id) ? pricing.value.models[id] : {})
  if (accessChanged || rateChanged) {
    const access = modelAccess([id], enabledDraft.value, pairs)
    const nextPricing = { ...pricing.value, models: { ...pricing.value.models } }
    if (removeRate.value) delete nextPricing.models[id]
    else if (rateChanged) nextPricing.models[id] = copy(draft.value)

    if (props.webCatalog) {
      allowlist.value = access.list
      aliases.value = access.pairs
      pricing.value = nextPricing
      changed.value = true
    } else if (!await save(access.list, access.pairs, nextPricing)) {
      return
    }
  }
  inspection.value = ''
  if (props.webCatalog && mode.value === 'models' && !visible.value.includes(id)) {
    void nextTick(() => searchInput.value?.focus())
  }
}

function selectMode(next: typeof mode.value) { mode.value = next }

function browseAllModels() {
  enabledOnly.value = false
  searchInput.value?.focus()
}

async function save(list = allowlist.value, aliasEntries = aliases.value, rates = pricing.value) {
  if (!rates) return false
  const pairs = aliasEntries.map(([alias, model]) => [alias.trim(), model.trim()] as const).filter(([alias, model]) => alias || model)
  if (pairs.some(([alias, model]) => !alias || !model) || new Set(pairs.map(([alias]) => alias)).size !== pairs.length) {
    feedback.value = `请填写唯一的${props.webCatalog ? '别名' : '映射名称'}及其目标模型。`
    return false
  }
  const sorted = [...list].sort()
  if (!await settings.save({ allowlist: sorted, allowed: sorted, model_allowlist: sorted, model_map: Object.fromEntries(pairs), pricing: copy(rates) })) return false
  if (!props.webCatalog) feedback.value = ''
  const value = settings.current.value?.value
  if (value) install(value)
  return true
}

async function searchCatalog() {
  try {
    const result = await api.request<{ items?: typeof catalog.value }>(query('/admin/price-catalog', { search: catalogSearch.value }))
    catalog.value = result.items ?? []
    if (!catalog.value.length) feedback.value = '未找到匹配的参考价'
  } catch (error) { feedback.value = errorText(error) }
}
</script>

<template>
  <div v-if="webCatalog" class="segmented">
    <button :aria-pressed="mode === 'models'" @click="selectMode('models')">上游模型</button>
    <button :aria-pressed="mode === 'aliases'" @click="selectMode('aliases')">别名管理</button>
    <button :aria-pressed="mode === 'prices'" @click="selectMode('prices')">价格管理</button>
  </div>
  <p v-if="upstreamError" class="notice" role="status">暂时无法确认上游模型。{{ upstreamError }}</p>
  <section v-if="missing.length" class="panel">
    <p>上游已下架 {{ missing.join('、') }}。移除会一并清理对应{{ mappingLabel }}。</p>
    <div class="actions">
      <button :disabled="busy || !pricing" @click="removeMissing">{{ webCatalog ? '移除并待保存' : '移除' }}</button>
      <button :disabled="busy" @click="missing = []">保留</button>
    </div>
  </section>
  <div v-if="mode === 'models'" class="panel flush" :class="{ 'model-list list-panel': !webCatalog && !onboarding }">
    <div v-if="webCatalog" class="catalog-tools">
      <div class="catalog-toolbar">
        <div class="segmented" role="group" aria-label="模型范围">
          <button :aria-pressed="enabledOnly" @click="enabledOnly = true">已启用 <span class="mono">{{ allowlist.length }}</span></button>
          <button :aria-pressed="!enabledOnly" @click="enabledOnly = false">全部模型 <span v-if="upstreamHealthy" class="mono">{{ modelIDs.length }}</span></button>
        </div>
        <div class="catalog-search">
          <input ref="searchInput" v-model.trim="search" type="search" aria-label="搜索模型" placeholder="搜索模型 ID 或别名" />
          <button :disabled="refreshBusy || busy" @click="fetchUpstream(true)">{{ refreshBusy ? '读取中…' : '刷新上游模型' }}</button>
        </div>
      </div>
      <div v-if="visible.length && (search || !enabledOnly)" class="table-footer catalog-actions">
        <small v-if="search" role="status">{{ visible.length }} 个匹配模型</small>
        <button v-if="!enabledOnly && canEnableVisible" class="link-button" :disabled="busy || !pricing" @click="setEnabled(visible, true)">启用{{ search ? '搜索结果' : '全部模型' }}</button>
        <button v-if="canDisableVisible" class="link-button" :disabled="busy || !pricing" @click="setEnabled(visible, false)">停用{{ search ? '搜索结果' : '全部模型' }}</button>
      </div>
    </div>
    <div v-else class="table-controls model-search-controls">
      <div class="model-search-row">
        <input ref="searchInput" v-model.trim="search" type="search" aria-label="搜索模型" placeholder="搜索模型" />
        <label class="checkbox"><input v-model="enabledOnly" type="checkbox" />仅显示已启用</label>
        <button :disabled="busy || !pricing || !canEnableVisible" @click="setEnabled(visible, true)">全部启用</button>
        <button :disabled="busy || !pricing || !canDisableVisible" @click="setEnabled(visible, false)">全部取消</button>
        <button class="refresh-models" :disabled="refreshBusy || busy" @click="fetchUpstream(true)">{{ refreshBusy ? '读取中…' : '刷新上游模型' }}</button>
      </div>
    </div>
    <div ref="modelScroll" class="table-scroll list-scroll" :tabindex="!webCatalog && !onboarding ? 0 : undefined" role="region" aria-label="上游模型列表">
      <table :class="{ 'web-model-table': webCatalog }">
        <thead>
          <tr>
            <th scope="col">上游模型</th><th scope="col">{{ webCatalog ? '启用状态' : '白名单' }}</th>
            <th v-if="!webCatalog" scope="col">映射</th><th v-if="!webCatalog" scope="col">费率</th>
            <th scope="col">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="id in visible" :key="id">
            <td class="model-id">
              <CopyButton v-if="webCatalog" :value="id" :label="id" button-class="link-button mono model-id-button" :button-title="'复制模型 ID ' + id" />
              <div v-else class="model-id-with-copy">
                <span class="mono">{{ id }}</span>
                <CopyButton :value="id" button-class="bare model-copy-button" :button-title="'复制模型 ID ' + id" hide-success>
                  <span class="model-copy-icon" aria-hidden="true" />
                </CopyButton>
              </div>
              <small v-if="webCatalog" class="model-meta">
                <span v-if="aliasesByModel.has(id)">别名 <span class="mono">{{ aliasesByModel.get(id)?.join('、') }}</span></span>
                <span>{{ hasRate(id) ? '已设费率' : '未设费率' }}</span>
              </small>
              <small v-if="!upstreamIDs.has(id)">{{ upstreamHealthy ? '上游已下架' : '待上游确认' }}</small>
            </td>
            <td>
              <label class="checkbox" :class="{ 'model-enabled': webCatalog && enabledIDs.has(id) }">
                <input type="checkbox" :role="webCatalog ? undefined : 'switch'" :class="{ 'model-switch': !webCatalog }"
                  :aria-label="'启用 ' + id" :checked="enabledIDs.has(id)" :disabled="busy || !pricing || (!enabledIDs.has(id) && !upstreamIDs.has(id))" @change="toggleModel(id, $event)" />
                <template v-if="webCatalog">{{ enabledIDs.has(id) ? '已启用' : '已停用' }}</template>
              </label>
            </td>
            <td v-if="!webCatalog" class="mono">{{ aliasesByModel.get(id)?.join('、') || '—' }}</td>
            <td v-if="!webCatalog">{{ hasRate(id) ? '已设置' : '未设置' }}</td>
            <td>
              <button class="link-button" :disabled="busy || !pricing" @click="inspect(id)">编辑配置</button>
            </td>
          </tr>
          <tr v-if="!visible.length">
            <td :colspan="webCatalog ? 3 : 5" class="empty catalog-empty">
              <template v-if="!webCatalog && refreshBusy">正在读取上游模型…</template>
              <template v-else-if="!webCatalog">没有符合条件的上游模型</template>
              <template v-else-if="!pricing && busy">正在读取模型配置…</template>
              <template v-else-if="!enabledOnly && refreshBusy">正在读取上游模型…</template>
              <template v-else-if="enabledOnly">
                <p>{{ search && allowlist.length ? '已启用的模型中没有匹配项' : '暂无已启用的模型' }}</p>
                <button class="link-button" @click="browseAllModels">{{ search ? '在全部模型中搜索' : '浏览全部模型' }}</button>
              </template>
              <template v-else>{{ search ? '没有匹配的模型' : '暂无上游模型' }}</template>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
  <section v-else-if="mode === 'aliases'" class="panel form-stack">
    <div class="section-head"><h2>调用别名</h2><button :disabled="busy" @click="aliases.push(['', '']); changed = true">新增别名</button></div>
    <div v-for="(entry, index) in aliases" :key="index" class="form-grid">
      <label>客户端别名<input v-model.trim="entry[0]" :disabled="busy" @input="changed = true" /></label>
      <label>上游模型<select v-model="entry[1]" :disabled="busy" @change="changed = true"><option value="">请选择</option><option v-for="id in [...new Set([...(webCatalog ? allowlist : modelIDs), entry[1]].filter(Boolean))]" :key="id" :value="id">{{ id }}</option></select></label>
      <button :disabled="busy" @click="aliases.splice(index, 1); changed = true">移除</button>
    </div>
    <p v-if="!aliases.length" class="empty">暂无别名</p>
  </section>
  <template v-else-if="webCatalog && pricing">
    <section class="panel flush" aria-label="模型费率">
      <div class="table-controls model-search-controls">
        <label :for="modelSearchId">搜索模型</label>
        <input :id="modelSearchId" v-model.trim="priceSearch" type="search" placeholder="模型 ID" />
      </div>
      <div class="table-scroll"><table><thead><tr><th>模型</th><th>费率</th><th>操作</th></tr></thead><tbody>
        <tr v-for="id in priceModelIDs" :key="id">
          <td><CopyButton :value="id" :label="id" button-class="link-button mono model-id-button" :button-title="'复制模型 ID ' + id" /></td>
          <td>{{ hasRate(id) ? '已设置' : '未设置' }}</td>
          <td><button class="link-button" :disabled="busy" @click="inspect(id)">编辑配置</button></td>
        </tr>
        <tr v-if="!priceModelIDs.length"><td colspan="3" class="empty">没有符合条件的模型</td></tr>
      </tbody></table></div>
    </section>
    <section class="panel">
      <h2>参考价目录</h2>
      <form class="search-form model-search-controls" @submit.prevent="searchCatalog">
        <label :for="catalogSearchId">模型名称</label>
        <div class="model-search-row">
          <input :id="catalogSearchId" v-model.trim="catalogSearch" type="search" />
          <button>查询</button>
        </div>
      </form>
      <ul class="catalog-list">
        <li v-for="entry in catalog" :key="entry.id"><strong class="mono">{{ entry.id }}</strong><p v-if="entry.note">{{ entry.note }}</p><a v-if="entry.url?.startsWith('https://')" :href="entry.url" target="_blank" rel="noreferrer">{{ entry.label || '价格来源' }}</a></li>
      </ul>
    </section>
  </template>
  <div v-if="webCatalog" class="actions save-bar catalog-save">
    <button class="primary" :disabled="busy || !changed" @click="save()">保存模型配置</button>
    <small v-if="changed && !feedback" role="status">有未保存的更改</small>
    <SettingsNotice :feedback="feedback" :conflict="conflict" :latest="latest" @reload="settings.refreshRevision()" />
  </div>
  <div v-else-if="!inspection && feedback" class="actions">
    <SettingsNotice :feedback="feedback" :conflict="conflict" @reload="reloadDesktopSettings" />
    <button v-if="!busy && !settings.current.value" type="button" :disabled="refreshBusy" @click="loadSettings">重新读取模型配置</button>
  </div>
  <Inspector v-if="inspection && pricing" :title="inspection" @close="!busy && (inspection = '')">
    <form class="form-stack" :inert="busy" @submit.prevent="submitModel">
      <section class="form-stack model-access-editor">
        <h3>模型接入</h3>
        <label class="checkbox"><input v-model="enabledDraft" type="checkbox" :disabled="!canToggleDraft" @change="aliasError = ''" />启用模型</label>
        <p v-if="!canToggleDraft" class="muted">{{ upstreamHealthy ? '当前上游未提供此模型。' : '暂时无法确认此模型的上游可用性。' }}</p>
        <template v-if="enabledDraft">
          <div class="section-head"><span>调用{{ mappingLabel }}</span><button type="button" @click="aliasDraft.push('')">新增{{ mappingLabel }}</button></div>
          <div v-for="(_, index) in aliasDraft" :key="index" class="model-alias-field">
            <input v-model="aliasDraft[index]" :aria-label="`调用${mappingLabel} ${index + 1}`" placeholder="客户端使用的模型名称" @input="aliasError = ''" />
            <button type="button" :aria-label="`移除${mappingLabel} ${index + 1}`" @click="aliasDraft.splice(index, 1); aliasError = ''">移除</button>
          </div>
        </template>
        <p v-else-if="aliasesByModel.has(inspection)" class="muted">停用后会移除调用{{ mappingLabel }}。</p>
        <p v-if="aliasError" class="error" role="alert">{{ aliasError }}</p>
      </section>
      <div class="section-head">
        <h3>本地计费 <small class="rate-unit">元 / {{ Number(pricing.per).toLocaleString('zh-CN') }} Token</small></h3>
        <button v-if="hasRate(inspection)" type="button" @click="removeRate = !removeRate">{{ removeRate ? '撤销移除费率' : '移除费率' }}</button>
      </div>
      <p v-if="removeRate" class="muted">{{ webCatalog ? '应用草稿后将移除此模型的费率规则。' : '保存后将移除此模型的费率规则。' }}</p>
      <template v-else>
        <RateFields v-model="draft" />
        <div class="panel">
          <button type="button" @click="loadReference">查看参考价</button>
          <p v-if="referenceStatus" role="status">{{ referenceStatus }}</p>
          <div v-if="reference" class="form-stack">
            <span>{{ [reference.scope, referenceDate].filter(Boolean).join(' · ') }}</span>
            <p v-if="reference.note">{{ reference.note }}</p>
            <a v-if="reference.url?.startsWith('https://')" :href="reference.url" target="_blank" rel="noreferrer">{{ reference.label || '价格来源' }}</a>
            <div v-if="reference.rates" class="table-scroll">
              <table><thead><tr><th>项目</th><th>当前草稿（{{ pricing.per }}）</th><th>参考价（{{ referenceUnit }}）</th></tr></thead><tbody>
                <tr v-for="[key, label] in [['input', '输入'], ['output', '输出'], ['cache_read', '缓存命中']] as const" :key="key"><td>{{ label }}</td><td>{{ draft[key] ?? '—' }}</td><td>{{ reference.rates[key] ?? '—' }}</td></tr>
                <tr v-for="tier in reference.rates.input_tiers || []" :key="tier.above"><td>输入超过 {{ tier.above }}</td><td>—</td><td>{{ tier.input ?? '—' }} / {{ tier.output ?? '—' }} / {{ tier.cache_read ?? '—' }}</td></tr>
                <template v-if="reference.rates.peak_windows?.length">
                  <tr><td>峰时时段</td><td>{{ displayWindows(draft.peak_windows ?? []) || '全天' }}</td><td>{{ displayWindows(reference.rates.peak_windows) }}</td></tr>
                  <tr><td>谷时时段</td><td>{{ displayOffpeakWindows(draft.peak_windows ?? []) }}</td><td>{{ displayOffpeakWindows(reference.rates.peak_windows) }}</td></tr>
                  <tr><td>峰时／谷时倍率</td><td>{{ draft.peak_multiplier ?? 1 }}／{{ draft.offpeak_multiplier ?? 1 }}</td><td>{{ reference.rates.peak_multiplier ?? 1 }}／{{ reference.rates.offpeak_multiplier ?? 1 }}</td></tr>
                </template>
              </tbody></table>
            </div>
            <button v-if="reference.rates" type="button" @click="fillReference">确认填入草稿</button>
          </div>
        </div>
      </template>
      <div class="actions catalog-editor-actions">
        <SettingsNotice v-if="!webCatalog && feedback" :feedback="feedback" :conflict="conflict" :latest="latest" @reload="reloadDesktopSettings" />
        <button class="primary" :disabled="busy">{{ webCatalog ? '应用配置草稿' : busy ? '保存中…' : '保存' }}</button>
      </div>
    </form>
  </Inspector>
</template>

<style scoped>
.model-search-controls { display: grid; justify-items: start; gap: 6px; }
.model-search-row { display: flex; align-items: center; flex-wrap: wrap; justify-self: stretch; gap: 8px; }
.model-search-controls > input[type=search], .model-search-row > input[type=search] { width: 162px; min-width: 0; max-width: 100%; }
.model-search-row > button { min-height: 38px; }
.refresh-models { margin-inline-start: auto; }
:deep(.model-id-button) { min-height: 24px; color: inherit; white-space: inherit; overflow-wrap: inherit; }
:deep(.model-id-button:hover) { color: var(--brand); text-decoration: underline; }
.model-id-with-copy { display: inline-flex; gap: 6px; align-items: center; }
:deep(.model-copy-button) { width: 26px; min-height: 26px; padding: 0; color: var(--brand); }
.model-copy-icon { position: relative; width: 14px; height: 14px; }
.model-copy-icon::before, .model-copy-icon::after {
  content: '';
  position: absolute;
  width: 10px;
  height: 10px;
  border: 1px solid currentColor;
  border-radius: 2px;
}
.model-copy-icon::before { inset: 0 auto auto 0; }
.model-copy-icon::after { inset: auto 0 0 auto; background: var(--panel); }
input.model-switch {
  appearance: none;
  display: flex;
  align-items: center;
  flex: 0 0 34px;
  width: 34px;
  height: 20px;
  padding: 2px;
  border: 1px solid var(--muted);
  border-radius: 999px;
  background: var(--field);
  color: var(--muted);
  cursor: pointer;
}
input.model-switch::before {
  content: '';
  width: 14px;
  height: 14px;
  border-radius: 50%;
  background: currentColor;
  transition: transform 120ms ease;
}
input.model-switch:checked { border-color: var(--brand); background: var(--brand); color: var(--brand-ink); }
input.model-switch:checked::before { transform: translateX(14px); }
input.model-switch:disabled { opacity: .54; cursor: default; }
@media (prefers-reduced-motion: reduce) {
  input.model-switch::before { transition: none; }
}
.catalog-toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  padding: 12px 16px;
}
.catalog-toolbar button { gap: 6px; min-height: 36px; }
.catalog-search { display: flex; flex: 0 1 460px; align-items: center; gap: 8px; min-width: 0; }
.catalog-search input { flex: 1; }
.catalog-tools + .table-scroll { margin-top: 0; }
.web-model-table .model-id { width: 100%; white-space: normal; overflow-wrap: anywhere; }
.web-model-table td, .web-model-table th { padding-inline: 16px; }
.web-model-table .checkbox { min-height: 32px; }
.web-model-table .model-enabled { color: var(--brand); }
.web-model-table .model-meta { display: flex; flex-wrap: wrap; gap: 2px 12px; margin-top: 3px; }
.web-model-table .catalog-empty { padding: 22px 12px; white-space: normal; }
.web-model-table tr:last-child td { border-bottom: 0; }
.catalog-actions { padding: 0 16px 8px; gap: 16px; }
.catalog-actions button { font-size: 13px; }
.catalog-save { border-top: 1px solid var(--line); gap: 12px; }
.model-access-editor { padding-bottom: 12px; border-bottom: 1px solid var(--line); }
.model-alias-field { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 8px; }
.rate-unit { margin-inline-start: 6px; font-weight: 400; }
.catalog-editor-actions { position: sticky; bottom: 0; padding: 8px 0; border-top: 1px solid var(--line); background: var(--panel); }
@media (max-width: 560px) {
  .catalog-toolbar { align-items: stretch; flex-direction: column; padding: 10px 12px; }
  .catalog-search { flex-basis: auto; }
  .web-model-table td, .web-model-table th { padding-inline: 10px; }
}
</style>
