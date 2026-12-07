<script setup lang="ts">
import { isTauri } from '@tauri-apps/api/core'
import { getCurrentWindow } from '@tauri-apps/api/window'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

const appWindow = isTauri() ? getCurrentWindow() : undefined
const maximized = ref(false)
const maximizeLabel = computed(() => maximized.value ? '还原窗口' : '最大化窗口')

async function updateMaximized() {
  if (appWindow) maximized.value = await appWindow.isMaximized()
}

function syncMaximized() {
  void updateMaximized().catch(console.error)
}

async function operate(action: 'minimize' | 'toggleMaximize' | 'close') {
  if (!appWindow) return
  try {
    await appWindow[action]()
    if (action === 'toggleMaximize') await updateMaximized()
  } catch (error) {
    console.error(error)
  }
}

onMounted(() => {
  window.addEventListener('resize', syncMaximized)
  syncMaximized()
})
onBeforeUnmount(() => window.removeEventListener('resize', syncMaximized))
</script>

<template>
  <div v-if="appWindow" class="window-controls" role="group" aria-label="窗口操作">
    <button type="button" aria-label="最小化窗口" title="最小化窗口" @click="operate('minimize')">
      <span class="minimize-icon" aria-hidden="true"></span>
    </button>
    <button type="button" :aria-label="maximizeLabel" :title="maximizeLabel" @click="operate('toggleMaximize')">
      <span :class="maximized ? 'restore-icon' : 'maximize-icon'" aria-hidden="true"></span>
    </button>
    <button type="button" class="close-button" aria-label="关闭窗口" title="关闭窗口" @click="operate('close')">
      <span class="close-icon" aria-hidden="true"></span>
    </button>
  </div>
</template>

<style scoped>
.window-controls {
  display: flex;
  gap: 2px;
  margin-inline-start: auto;
}

.window-controls button {
  width: 42px;
  min-height: 34px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--muted);
  transition: background-color 120ms ease, color 120ms ease;
}

.window-controls button:hover {
  background: var(--panel-alt);
  color: var(--text);
}

.window-controls .close-button:hover {
  background: #b4232d;
  color: #fff;
}

.minimize-icon { width: 11px; border-top: 1px solid; }
.maximize-icon { width: 10px; height: 10px; border: 1px solid; }

.restore-icon,
.close-icon {
  position: relative;
  width: 12px;
  height: 12px;
}

.restore-icon::before,
.restore-icon::after {
  content: "";
  position: absolute;
  width: 8px;
  height: 8px;
  border: 1px solid;
}

.restore-icon::before { top: 1px; right: 1px; }
.restore-icon::after { bottom: 1px; left: 1px; background: var(--panel); }
.window-controls button:hover .restore-icon::after { background: var(--panel-alt); }

.close-icon::before,
.close-icon::after {
  content: "";
  position: absolute;
  inset: 50% 0 auto;
  border-top: 1px solid;
  transform: rotate(45deg);
}

.close-icon::after { transform: rotate(-45deg); }
</style>
