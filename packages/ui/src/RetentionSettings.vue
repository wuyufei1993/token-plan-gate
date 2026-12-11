<script setup lang="ts">
import { onMounted, reactive } from 'vue'
import SettingsNotice from './SettingsNotice.vue'
import { useSettings } from './useSettings'

interface Retention { days: number; max_mib: number; capture_kib: number; metadata_days: number }
const settings = useSettings<Retention>('retention')
const { busy, feedback, conflict, latest } = settings
const draft = reactive<Retention>({ days: 14, max_mib: 256, capture_kib: 1024, metadata_days: 90 })
onMounted(async () => { Object.assign(draft, await settings.load()) })
</script>

<template>
  <section id="retention" class="panel">
    <form class="form-stack" @submit.prevent="settings.save({ ...draft })">
      <h2>记录存储</h2>
      <div class="form-grid">
        <label>正文保留（天）<input v-model.number="draft.days" type="number" min="0" required /></label>
        <label>正文容量（MiB）<input v-model.number="draft.max_mib" type="number" min="0" required /></label>
        <label>单次采集（KiB）<input v-model.number="draft.capture_kib" type="number" min="0" required /></label>
        <label>元数据保留（天）<input v-model.number="draft.metadata_days" type="number" min="0" max="3650" required /></label>
      </div>
      <p class="muted">任一正文限制设为 0 时停止采集正文。元数据可永久保留（0）或设为 35–3650 天。</p>
      <div class="actions"><button class="primary" :disabled="busy || !settings.current.value">保存保留策略</button></div>
      <SettingsNotice :feedback="feedback" :conflict="conflict" :latest="latest" @reload="settings.refreshRevision()" />
    </form>
  </section>
</template>
