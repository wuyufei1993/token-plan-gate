<script setup lang="ts">
const props = withDefaults(defineProps<{
  name: 'zap' | 'activity' | 'models' | 'wallet' | 'tokens' | 'calendar'
  size?: number
}>(), { size: 17 })

const paths = {
  zap: 'M13 2 4 14h7l-1 8 9-12h-7l1-8Z',
  activity: 'M4 6h16M4 12h16M4 18h10M2 6h.01M2 12h.01M2 18h.01',
  models: 'M12 3 20 7.5v9L12 21l-8-4.5v-9L12 3Zm0 9 8-4.5M12 12 4 7.5M12 12v9',
  wallet: 'M3 7a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2M3 7v10a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-4M3 7h18M21 13h-4a2 2 0 0 0 0 4h4v-4Z',
  tokens: 'M4 4h7v7H4V4Zm9 0h7v7h-7V4ZM4 13h7v7H4v-7Zm9 0h7v7h-7v-7Z',
  calendar: 'M4 6a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6Zm0 4h16M8 3v4m8-4v4',
}
</script>

<template>
  <svg
    :width="props.size"
    :height="props.size"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.7"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
  >
    <path :d="paths[props.name]" />
  </svg>
</template>
