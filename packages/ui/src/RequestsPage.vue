<script setup lang="ts">
import { computed, inject, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { adminClient, errorText, query, timeLabel } from './client'
import { emptyFilters, type Filters, type FilterOptions, type RequestList, type RequestRow } from './requests'
import RequestTable from './RequestTable.vue'
import RequestInspector from './RequestInspector.vue'
import DateRangePicker from './DateRangePicker.vue'
import { useRequestDetails } from './useRequestDetails'

const props = defineProps<{ initial?: Partial<Filters>; title: string; desktop?: boolean }>()
const api = inject(adminClient)!
const draft = reactive<Filters>(emptyFilters())
const active = ref<Filters>(emptyFilters())
const outcome = ref('')
const outcomes = [['', '全部'], ['success', '成功'], ['failure', '失败或未完成']]
const page = ref(0)
const size = 35
const cursors = ref<string[]>([])
const rows = ref<RequestRow[]>([])
const options = ref<FilterOptions>({})
const total = ref<number>()
const nextCursor = ref<string | null>(null)
const { selected, openDetails, closeDetails } = useRequestDetails()
const busy = ref(false)
const error = ref('')
const dateError = computed(() => draft.start_date && draft.end_date && draft.start_date > draft.end_date
  ? '开始日期不能晚于结束日期'
  : '')
const filtersVisible = ref(window.innerWidth >= 560)
let requestNumber = 0
let searchTimer: number | undefined

watch(() => props.initial, (initial) => {
  Object.assign(draft, emptyFilters(), initial)
  if (props.desktop) draft.type = ''
}, { immediate: true })

watch(() => ({ ...draft, outcome: outcome.value }), (next, previous) => {
  window.clearTimeout(searchTimer)
  if (previous && next.start_date === previous.start_date && next.end_date === previous.end_date
      && next.type === previous.type && next.outcome === previous.outcome) {
    searchTimer = window.setTimeout(refresh, 240)
  } else {
    refresh()
  }
}, { immediate: true })

onBeforeUnmount(() => window.clearTimeout(searchTimer))

async function load() {
  const number = ++requestNumber
  busy.value = true
  error.value = ''
  try {
    const result = await api.request<RequestList>(query('/admin/requests', {
      ...active.value, outcome: outcome.value, limit: size, offset: page.value * size,
      cursor: cursors.value[page.value - 1], include_filters: 1,
    }))
    if (number !== requestNumber) return
    rows.value = result.items ?? []
    options.value = result.filters ?? result.options ?? options.value
    total.value = result.total
    nextCursor.value = result.next_cursor ?? null
  } catch (cause) {
    if (number === requestNumber) error.value = errorText(cause)
  } finally {
    if (number === requestNumber) busy.value = false
  }
}

function refresh() {
  window.clearTimeout(searchTimer)
  if (dateError.value) return
  active.value = { ...draft }
  page.value = 0
  cursors.value = []
  void load()
}

function reset() {
  Object.assign(draft, emptyFilters())
  outcome.value = ''
}

function move(direction: number) {
  if (direction === 1 && nextCursor.value) cursors.value[page.value] = nextCursor.value
  page.value += direction
  void load()
}
</script>

<template>
  <RequestInspector v-if="selected" :id="selected" :back-label="title" @close="closeDetails" />
  <div :hidden="!!selected" class="workspace-stack requests-list">
    <div v-if="!props.desktop" class="segmented" aria-label="结果分组">
      <button v-for="[id, label] in outcomes" :key="id" :aria-pressed="outcome === id" @click="outcome = id">{{ label }}</button>
    </div>
    <details class="panel filter-panel" :open="filtersVisible">
      <summary>{{ props.desktop ? '搜索' : '筛选请求' }}</summary>
      <form class="filter-form" @submit.prevent="refresh">
        <DateRangePicker :start="draft.start_date" :end="draft.end_date" @change="Object.assign(draft, $event)" />
        <label>模型<input v-model.trim="draft.model" list="request-models" /><datalist id="request-models"><option v-for="model in options.models || []" :key="model" :value="model" /></datalist></label>
        <label>来源 IP<input v-model.trim="draft.client_ip" list="request-ips" /><datalist id="request-ips"><option v-for="ip in options.client_ips || []" :key="ip" :value="ip" /></datalist></label>
        <label v-if="props.desktop">结果<select v-model="outcome"><option v-for="[id, label] in outcomes" :key="id" :value="id">{{ label }}</option></select></label>
        <label v-else>类型<select v-model="draft.type"><option value="">全部</option><option value="normal">普通</option><option value="stream">流式</option></select></label>
        <div class="actions">
          <button class="primary" :disabled="busy || !!dateError">刷新</button>
          <button type="button" @click="reset">重置</button>
        </div>
      </form>
    </details>
    <p v-if="dateError || error" class="error" role="alert">{{ dateError || error }}</p>
    <section class="panel flush list-panel">
      <RequestTable :rows="rows" :busy="busy" @select="openDetails" />
      <div class="table-footer">
        <small>第 {{ page + 1 }} 页<span v-if="total != null"> · 共 {{ total }} 条</span><span v-if="options.oldest"> · 最早记录 {{ timeLabel(options.oldest) }}</span></small>
        <button :disabled="page === 0 || busy" @click="move(-1)">上一页</button>
        <button :disabled="busy || (!nextCursor && (total == null || (page + 1) * size >= total))" @click="move(1)">下一页</button>
      </div>
    </section>
  </div>
</template>
