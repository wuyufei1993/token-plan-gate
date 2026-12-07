<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'

const props = defineProps<{ title: string; inline?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const drawer = ref<HTMLElement>()
let previous: HTMLElement | null = null

onMounted(async () => {
  previous = document.activeElement instanceof HTMLElement ? document.activeElement : null
  if (!props.inline && drawer.value instanceof HTMLDialogElement) drawer.value.showModal()
  await nextTick()
  drawer.value?.querySelector('button')?.focus()
})

onBeforeUnmount(() => {
  const focused = previous
  void nextTick(() => focused?.focus())
})
</script>

<template>
  <component :is="inline ? 'aside' : 'dialog'" ref="drawer" :class="inline ? 'inline-inspector panel' : 'inspector'" aria-labelledby="inspector-title" @cancel.prevent="emit('close')" @keydown.esc.prevent="emit('close')">
    <header class="section-head"><h2 id="inspector-title">{{ title }}</h2><button type="button" @click="emit('close')">关闭</button></header>
    <slot />
  </component>
</template>
