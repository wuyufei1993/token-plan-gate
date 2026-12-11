<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { errorText } from '@token-plan-gate/ui/client'
import { client } from './client'

interface StartupState {
  enabled: boolean
  pending: string | null
  blocked: boolean
}

const enabled = ref(false)
const blocked = ref(false)
const pending = ref('')
const loading = ref(true)
const startupError = ref('')
const startupPath = '/admin/settings/autostart'

function apply(state: StartupState) {
  enabled.value = state.enabled
  blocked.value = state.blocked
  pending.value = state.pending ?? ''
}

async function readStartup() {
  apply(await client.request<StartupState>(startupPath))
}

async function updateStartup(event: Event) {
  const input = event.currentTarget as HTMLInputElement
  loading.value = true
  startupError.value = ''
  try {
    apply(await client.request<StartupState>(startupPath, 'PUT', { enabled: input.checked }))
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
    <p v-if="blocked"><small>该启动项已在「任务管理器 → 启动应用」中被禁用，登录时不会自动启动。重新勾选上方选项可恢复。</small></p>
    <p v-if="pending" role="alert" class="error">{{ pending }}</p>
    <p v-if="pending"><small>请以管理员身份运行程序后再关闭，或卸载后重新安装。</small></p>
    <p v-if="startupError" role="alert" class="error">{{ startupError }}</p>
  </section>
</template>
