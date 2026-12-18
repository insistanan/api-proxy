import { formatNumber } from '@/shared/utils/format'

export const PERSISTENT_EFFORT = 'persistent'

export interface CodexDefaultSelection {
  model: string
  effort: string
  fastMode: boolean
  persistentMode: boolean
}

export const formatContextWindow = (value: number) => {
  if (value >= 1048576 && value % 1048576 === 0) return `${value / 1048576}M`
  if (value >= 1000000 && value % 1000000 === 0) return `${value / 1000000}M`
  if (value >= 1000 && value % 1000 === 0) return `${value / 1000}K`
  return formatNumber(value)
}
