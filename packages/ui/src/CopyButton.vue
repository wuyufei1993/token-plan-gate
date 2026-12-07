<script setup lang="ts">
import { ref } from 'vue'
import { clipboard } from './client'

const props = defineProps<{
  value?: string
  load?: () => Promise<string>
  label?: string
  buttonClass?: string
  buttonTitle?: string
  hideSuccess?: boolean
}>()
const status = ref('')
async function copy() {
  try {
    await clipboard(props.load ? await props.load() : props.value ?? '')
    status.value = props.hideSuccess ? '' : '已复制'
  } catch {
    status.value = '复制失败'
  }
}
</script>

<template>
  <span class="copy-action">
    <button type="button" :class="buttonClass" :title="buttonTitle" :aria-label="buttonTitle" @click="copy">
      <slot>{{ label || '复制' }}</slot>
    </button>
    <span v-if="status" role="status" class="muted">{{ status }}</span>
  </span>
</template>
