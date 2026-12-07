<script setup lang="ts">
const props = withDefaults(defineProps<{ name: 'play' | 'stop' | 'arrow' | 'zap' | 'activity' | 'models' | 'shield'; size?: number }>(), { size: 20 })
const paths = {
  play: 'm8 5 11 7-11 7V5Z',
  stop: 'M7 7h10v10H7z',
  arrow: 'M5 12h14m-6-6 6 6-6 6',
  zap: 'm13 2-9 12h7l-1 8 9-12h-7l1-8Z',
  activity: 'M4 6h16M4 12h16M4 18h10M2 6h.01M2 12h.01M2 18h.01',
  models: 'm12 3 8 4.5v9L12 21l-8-4.5v-9L12 3Zm0 9 8-4.5M12 12 4 7.5M12 12v9',
  shield: 'm12 3 8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6l8-3Zm-3 9 2 2 4-5',
}
</script>

<template>
  <svg :width="props.size" :height="props.size" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
    <path :d="paths[props.name]" />
  </svg>
</template>
