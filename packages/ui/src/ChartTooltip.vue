<script setup lang="ts">
defineProps<{
  anchor?: number
  title?: string
  rows: [label: string, value: string][]
}>()
</script>

<template>
  <div role="status" aria-atomic="true">
    <div v-if="anchor != null" class="chart-tooltip" :class="{ 'opens-left': anchor > 50 }" :style="{ '--anchor': `${anchor}%` }">
      <strong class="mono">{{ title }}</strong>
      <dl>
        <div v-for="[label, value] in rows" :key="label">
          <dt>{{ label }}</dt>
          <dd class="mono">{{ value }}</dd>
        </div>
      </dl>
    </div>
  </div>
</template>

<style scoped>
.chart-tooltip {
  --tooltip-width: 10.5rem;
  --gap: 10px;
  --offset: var(--gap);
  position: absolute;
  z-index: 1;
  top: 0;
  left: clamp(0px, calc(var(--anchor) + var(--offset)), calc(100% - var(--tooltip-width)));
  width: min(100%, var(--tooltip-width));
  padding: 8px 10px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: var(--panel-alt);
  box-shadow: 0 4px 12px #0003;
  font-size: 12px;
  overflow-wrap: anywhere;
  pointer-events: none;
}
.chart-tooltip.opens-left { --offset: calc(-1 * (var(--tooltip-width) + var(--gap))); }
dl { margin: 4px 0 0; }
dl > div { display: flex; justify-content: space-between; gap: 8px; }
dt { color: var(--muted); }
dd { min-width: 0; margin: 0; text-align: right; }
</style>
