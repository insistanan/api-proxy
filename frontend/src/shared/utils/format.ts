const trimFixed = (value: number, digits: number): string => value.toFixed(digits).replace(/\.?0+$/, '')

export function formatDuration(value?: number | null): string {
  if (value == null || !Number.isFinite(value) || value <= 0) return '--'
  if (value < 1000) return `${Math.round(value)} ms`
  if (value < 60000) return `${trimFixed(value / 1000, 1)} s`
  return `${trimFixed(value / 60000, 1)} min`
}

export function formatTokenCount(value?: number | null): string {
  if (value == null) return '0'
  if (!Number.isFinite(value)) return '--'
  const sign = value < 0 ? '-' : ''
  const abs = Math.abs(value)
  if (abs < 1000) return `${sign}${Math.round(abs)}`
  if (abs < 10000) return `${sign}${trimFixed(abs / 1000, 1)}k`
  if (abs < 100000000) {
    const wan = abs / 10000
    return `${sign}${wan >= 1000 ? Math.round(wan) : trimFixed(wan, 1)}万`
  }
  return `${sign}${trimFixed(abs / 100000000, 2)}亿`
}

/** 字节数按 1024 进制显示为 B / KB / MB，负值与非法值显示占位符。 */
export function formatBytes(value?: number | null): string {
  if (value == null || !Number.isFinite(value) || value < 0) return '--'
  if (value < 1024) return `${Math.round(value)} B`
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`
  return `${(value / 1024 / 1024).toFixed(1)} MB`
}

/** 固定按 MiB 显示（用于存储预算等已经以 MiB 计量的场景）。 */
export function formatMib(value?: number | null): string {
  if (value == null || !Number.isFinite(value) || value < 0) return '--'
  return `${(value / 1048576).toFixed(1)} MiB`
}

const numberFormatters = {
  0: new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 0 }),
  1: new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })
}

/** 保留千位分隔；计数用 0 位小数，带精度的统计指定小数位上限。 */
export function formatNumber(value?: number | null, maximumFractionDigits: keyof typeof numberFormatters = 0): string {
  if (value == null) return '0'
  return Number.isFinite(value) ? numberFormatters[maximumFractionDigits].format(value) : '--'
}

const compactFormatter = new Intl.NumberFormat('zh-CN', { notation: 'compact', maximumFractionDigits: 1 })

/** 图表坐标轴等场景的紧凑数字（1.2万 / 1亿），固定 zh-CN 且去掉本地化空格。 */
export function formatCompactNumber(value?: number | null): string {
  if (value == null || !Number.isFinite(value)) return '0'
  return compactFormatter.format(value).replace(/\s+/g, '')
}

export function maskApiKey(key: string): string {
  const trimmed = key.trim()
  if (trimmed.length <= 10) return `${trimmed.slice(0, 3)}***${trimmed.slice(-2)}`
  return `${trimmed.slice(0, 8)}***${trimmed.slice(-5)}`
}
