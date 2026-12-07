<script setup lang="ts">
import { displayOffpeakWindows, displayWindows, readWindows, type PeakWindow } from './peakWindows'

export interface Rates {
  input?: number
  output?: number
  cache_read?: number
}
export interface RateRule extends Rates {
  input_tiers?: (Rates & { above?: number })[]
  peak_windows?: PeakWindow[]
  peak_multiplier?: number
  offpeak_multiplier?: number
}
const rule = defineModel<RateRule>({ required: true })

function addTier() {
  rule.value.input_tiers ??= []
  rule.value.input_tiers.push({ above: undefined, input: rule.value.input, output: rule.value.output, cache_read: rule.value.cache_read })
}
function optional(event: Event): number | undefined {
  const input = event.target as HTMLInputElement
  return input.value.trim() ? input.valueAsNumber : undefined
}
const rates = [['input', '输入'], ['output', '输出'], ['cache_read', '缓存命中']] as const
</script>

<template>
  <div class="form-grid">
    <label v-for="[field, label] in rates" :key="field">{{ label }}<input :value="rule[field]" type="number" min="0" step="any" @input="rule[field] = optional($event)" /></label>
  </div>
  <div class="section-head"><h3>输入阶梯</h3><button type="button" @click="addTier">新增阶梯</button></div>
  <div v-for="(tier, index) in rule.input_tiers ?? []" :key="index" class="form-grid tier-row">
    <label>输入严格超过<input :value="tier.above" type="number" min="0" step="1" required @input="tier.above = optional($event)" /></label>
    <label v-for="[field, label] in rates" :key="field">{{ label }}<input :value="tier[field]" type="number" min="0" step="any" @input="tier[field] = optional($event)" /></label>
    <button type="button" @click="rule.input_tiers?.splice(index, 1)">移除</button>
  </div>
  <label>峰时时段（网关本地时间），每行一个，留空表示全天峰时
    <textarea :value="displayWindows(rule.peak_windows ?? [])" placeholder="全天" @change="rule.peak_windows = readWindows($event)" />
    <small>谷时时段 {{ displayOffpeakWindows(rule.peak_windows ?? []) }}</small>
  </label>
  <div class="form-grid">
    <label>峰时倍率，留空按 1 计算<input :value="rule.peak_multiplier" type="number" min="0" step="any" placeholder="1" @input="rule.peak_multiplier = optional($event)" /></label>
    <label>谷时倍率，留空按 1 计算<input :value="rule.offpeak_multiplier" type="number" min="0" step="any" placeholder="1" @input="rule.offpeak_multiplier = optional($event)" /></label>
  </div>
</template>
