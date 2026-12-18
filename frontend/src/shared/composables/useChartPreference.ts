import { shallowRef, watch } from 'vue'

export const CHART_DURATIONS = ['1h', '6h', '24h', 'today'] as const
export type ChartDuration = (typeof CHART_DURATIONS)[number]

const storageAvailable = (): boolean => {
  try {
    return typeof window !== 'undefined' && window.localStorage !== undefined
  } catch {
    return false
  }
}

const readPreference = (key: string): string | null => {
  if (!storageAvailable()) return null
  try {
    return window.localStorage.getItem(key)
  } catch {
    return null
  }
}

const writePreference = (key: string, value: string): void => {
  if (!storageAvailable()) return
  try {
    window.localStorage.setItem(key, value)
  } catch {
    /* 存储不可用时偏好退化为默认值 */
  }
}

/**
 * 图表视图与时间范围的本地偏好。
 *
 * 统一键格式 `${namespace}:${scope}:${viewKey|duration}`，并在选中值变化时自动落盘。
 *
 * @param namespace 存储命名空间，如 'keyTrendChart'、'requestStats'
 * @param scope 作用域，通常返回组件的 apiType / channelType（使用 getter 以响应切换）
 * @param views 合法视图列表，用于过滤历史残留值
 * @param defaults 非法或缺失时采用的默认视图与时间范围
 * @param options 可选自定义合法时间范围列表与视图键名（默认 'viewMode'）
 */
export function useChartPreference<V extends string, D extends string = ChartDuration>(
  namespace: string,
  scope: () => string,
  views: readonly V[],
  defaults: { view: V; duration: D },
  options: { durations?: readonly D[]; viewKey?: string } = {}
) {
  const validDurations: readonly string[] = options.durations ?? CHART_DURATIONS
  const viewKey = options.viewKey ?? 'viewMode'
  const keys = () => {
    const prefix = `${namespace}:${scope()}`
    return { view: `${prefix}:${viewKey}`, duration: `${prefix}:duration` }
  }

  const readPreferences = (): { view: V; duration: D } => {
    const savedView = readPreference(keys().view) as V | null
    const savedDuration = readPreference(keys().duration) as D | null
    return {
      view: savedView && views.includes(savedView) ? savedView : defaults.view,
      duration: savedDuration && validDurations.includes(savedDuration) ? savedDuration : defaults.duration
    }
  }

  const initial = readPreferences()
  const selectedView = shallowRef<V>(initial.view)
  const selectedDuration = shallowRef<D>(initial.duration)

  watch(selectedView, value => writePreference(keys().view, value))
  watch(selectedDuration, value => writePreference(keys().duration, value))

  /** 作用域变化时重新读取偏好；返回结果供调用方判断是否需要刷新数据。 */
  const loadPreferences = () => {
    const preferences = readPreferences()
    selectedView.value = preferences.view
    selectedDuration.value = preferences.duration
    return preferences
  }

  return { selectedView, selectedDuration, loadPreferences }
}
