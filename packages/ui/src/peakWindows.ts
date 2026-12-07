export type PeakWindow = [string, string]
type StoredWindow = PeakWindow | { start: string; end: string }

export function displayWindows(windows: StoredWindow[]): string {
  return windows.map(window => Array.isArray(window) ? window.join('-') : window.start + '-' + window.end).join('\n')
}

export function displayOffpeakWindows(windows: StoredWindow[]): string {
  const day = 24 * 60 * 60
  const seconds = (time: string) => {
    if (!/^(?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d)?$/.test(time)) return NaN
    const [hour, minute, second = 0] = time.split(':').map(Number)
    return hour * 3600 + minute * 60 + second
  }
  const format = (time: number) => {
    const second = time % 60
    const parts = [Math.floor(time / 3600) % 24, Math.floor(time / 60) % 60]
    if (second) parts.push(second)
    return parts.map(part => String(part).padStart(2, '0')).join(':')
  }
  const peak: [number, number][] = []
  for (const window of windows) {
    const [start, end] = (Array.isArray(window) ? window : [window.start, window.end]).map(seconds)
    if (!Number.isFinite(start) || !Number.isFinite(end)) return '—'
    if (start < end) peak.push([start, end])
    if (start > end) peak.push([start, day], [0, end])
  }
  if (!windows.length) return '无'
  if (!peak.length) return '全天'
  peak.sort(([a], [b]) => a - b)
  const [firstStart, firstEnd] = peak[0]
  let covered = firstEnd
  const gaps: string[] = []
  for (const [start, end] of peak.slice(1)) {
    if (start > covered) gaps.push(format(covered) + '–' + format(start))
    covered = Math.max(covered, end)
  }
  if (firstStart + day > covered) {
    const nextDay = covered < day ? '次日 ' : ''
    gaps.push(format(covered) + '–' + nextDay + format(firstStart))
  }
  return gaps.join('、') || '无'
}

export function readWindows(event: Event): PeakWindow[] {
  const field = event.target as HTMLTextAreaElement
  const lines = field.value.split('\n').map(line => line.trim()).filter(Boolean)
  field.setCustomValidity(lines.some(line => !/^\d{2}:\d{2}\s*-\s*\d{2}:\d{2}$/.test(line)) ? '时段格式应为 HH:MM-HH:MM' : '')
  return lines.map(line => {
    const [start, end = ''] = line.split('-').map(time => time.trim())
    return [start, end]
  })
}
