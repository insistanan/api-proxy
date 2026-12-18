/** 全站日期时间格式化的唯一来源。 */
export type DateInput = string | number | Date

/** 完整日期时间，例如 2026/11/14 15:30:00。 */
export function formatDateTime(value: DateInput, timeZone?: string): string {
  return new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone })
}

/** 指定时区的日期，供账本及森林统一展示。 */
export function formatDate(value: DateInput, timeZone?: string): string {
  return new Date(value).toLocaleDateString('zh-CN', { timeZone })
}

/** 短日期时间，例如 11/14 15:30。 */
export function formatShortDateTime(value: DateInput): string {
  return new Date(value).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false
  })
}

/** 24 小时时钟，默认时分，可选显示秒。 */
export function formatClockTime(value: DateInput, timeZone?: string, showSeconds = false): string {
  return new Date(value).toLocaleTimeString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
    second: showSeconds ? '2-digit' : undefined,
    hourCycle: 'h23',
    timeZone
  })
}

/** 24 小时时钟带毫秒，用于同秒内多次尝试的精确排障。 */
export function formatClockTimeMs(value: DateInput, timeZone?: string): string {
  const date = new Date(value)
  return `${formatClockTime(date, timeZone, true)}.${String(date.getMilliseconds()).padStart(3, '0')}`
}

/** 空值（含 0）返回 fallback，无法解析时返回原值便于排查，否则按 format 格式化。 */
export function formatDateTimeOr(
  value: DateInput | null | undefined,
  fallback = '--',
  format: (value: DateInput) => string = formatDateTime
): string {
  if (value === undefined || value === null || value === '' || value === 0) return fallback
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return String(value)
  return format(date)
}

/** 相对时间：一分钟内「刚刚」，一小时内「N 分钟前」，一天内「N 小时前」，更早显示完整时间。 */
export function formatRelativeTime(value: DateInput, now: number = Date.now()): string {
  const date = new Date(value)
  const diff = now - date.getTime()
  if (diff < 60_000) return '刚刚'
  if (diff < 3_600_000) return `${Math.floor(diff / 60_000)} 分钟前`
  if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时前`
  return formatDateTime(date)
}

/** datetime-local 控件所需的本地时间，不经过 UTC 换算。 */
export function toDateTimeLocal(value: DateInput): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  const pad = (part: number) => String(part).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}
