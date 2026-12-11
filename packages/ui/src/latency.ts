import type { RequestRow } from './requests'

/**
 * 请求性能分档：列表里靠颜色纵向扫视，快速认出「慢请求」。
 * 阈值参考 sub2api 使用记录的延迟列——首字按 10s/30s/60s，
 * 总耗时因流式请求天然更长而放宽到 1/3/5 分钟。
 */
export type LatencyTier = 'good' | 'warn' | 'slow' | 'critical'

interface Thresholds {
  warn: number
  slow: number
  critical: number
}

const FIRST_TOKEN_THRESHOLDS: Thresholds = { warn: 10_000, slow: 30_000, critical: 60_000 }
const DURATION_THRESHOLDS: Thresholds = { warn: 60_000, slow: 180_000, critical: 300_000 }

function classify(value: number | null | undefined, thresholds: Thresholds): LatencyTier | null {
  if (value == null || !Number.isFinite(value) || value < 0) return null
  if (value >= thresholds.critical) return 'critical'
  if (value >= thresholds.slow) return 'slow'
  if (value >= thresholds.warn) return 'warn'
  return 'good'
}

export function firstTokenTier(value: number | null | undefined): LatencyTier | null {
  return classify(value, FIRST_TOKEN_THRESHOLDS)
}

export function durationTier(value: number | null | undefined): LatencyTier | null {
  return classify(value, DURATION_THRESHOLDS)
}

export type RateRow = Pick<RequestRow, 'output_tokens' | 'duration_ms'>

/**
 * 输出 TPS 口径说明：数值容易被误读成「首字之后的解码速度」，
 * 列表表头与详情指标共用这一份文案，避免两处措辞漂移。
 */
export const OUTPUT_RATE_HINT = '输出 Token ÷ 总耗时，分母含首字等待、分子含上游计入输出的推理 Token，是端到端有效吞吐。'

const RATE_UNIT = 'tok/s'
const RATE_PRECISION = 1

/**
 * 输出 TPS = 输出 Token ÷ 总耗时。
 * 导出纯函数便于复用与单独校验；界面统一走 outputRateParts / outputRateLabel。
 */
export function outputRate(row: RateRow): number | null {
  const tokens = row.output_tokens
  const elapsed = row.duration_ms
  if (tokens == null || elapsed == null || !Number.isFinite(tokens) || !Number.isFinite(elapsed)) return null
  if (tokens <= 0 || elapsed <= 0) return null
  return (tokens * 1000) / elapsed
}

/**
 * 列表里把数值与单位拆开：`tok/s` 用次级字号渲染，列宽能省下一截，
 * 也让三行里的数值本身更对齐好扫视。精度与单位只在这里定义，
 * outputRateLabel 复用它，改口径不会漏改一处。
 */
export function outputRateParts(row: RateRow): { value: string; unit: string } {
  const rate = outputRate(row)
  return rate == null
    ? { value: '—', unit: '' }
    : { value: rate.toFixed(RATE_PRECISION), unit: RATE_UNIT }
}

/** 连单位一起输出的场合（悬浮提示、详情指标）。 */
export function outputRateLabel(row: RateRow): string {
  const { value, unit } = outputRateParts(row)
  return unit ? value + ' ' + unit : value
}
