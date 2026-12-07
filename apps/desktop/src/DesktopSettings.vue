<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { errorText } from '@token-plan-gate/ui/client'
import { client } from './client'

const enabled = ref(false)
const loading = ref(true)
const startupError = ref('')
const startupPath = '/admin/settings/autostart'

async function readStartup() {
  enabled.value = (await client.request<{ enabled: boolean }>(startupPath)).enabled
}

async function updateStartup(event: Event) {
  const input = event.currentTarget as HTMLInputElement
  loading.value = true
  startupError.value = ''
  try {
    const saved = await client.request<{ enabled: boolean }>(startupPath, 'PUT', { enabled: input.checked })
    enabled.value = saved.enabled
  } catch (error) {
    startupError.value = errorText(error)
    await readStartup().catch(() => undefined)
  } finally {
    input.checked = enabled.value
    loading.value = false
  }
}
onMounted(async () => {
  try { await readStartup() }
  catch (error) { startupError.value = errorText(error) }
  finally { loading.value = false }
})
</script>

<template>
  <section id="startup" class="panel form-stack">
    <h2>启动行为</h2>
    <label class="checkbox"><input type="checkbox" :checked="enabled" :disabled="loading" @change="updateStartup" />登录 Windows 后启动</label>
    <small>登录后在托盘启动，恢复网关上次的运行状态。</small>
    <p v-if="startupError" role="alert" class="error">{{ startupError }}</p>
  </section>
</template>
