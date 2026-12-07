<script setup lang="ts">
defineProps<{ feedback: string; conflict?: boolean; latest?: unknown }>()
const emit = defineEmits<{ reload: [] }>()
</script>
<template>
  <div class="actions" v-if="feedback">
    <p role="status">{{ feedback }}</p><button v-if="conflict" type="button" @click="emit('reload')">载入最新版本</button>
  </div>
  <details v-if="latest"><summary>查看最新已保存值</summary><pre>{{ JSON.stringify(latest, null, 2) }}</pre></details>
</template>
