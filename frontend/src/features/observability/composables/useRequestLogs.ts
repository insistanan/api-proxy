import { errorMessage } from '@/shared/utils/errors'
import { computed, onMounted, reactive, ref, shallowRef, toRefs, watch, type Ref } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useDebouncedAction } from '@/shared/composables/useDebouncedAction'
import { useRoute } from 'vue-router'
import { dimensionQuery, requestDimensions } from '@/features/observability/utils/logFilters'
import { toDateTimeLocal } from '@/shared/utils/datetime'
import type { LogAPIType, RequestLogEntry, RequestStatsDrill } from '@/types'
import { observabilityApi } from '@/api/observability'

type TypeFilter = LogAPIType | ''
export type DatePreset = 'today' | 'yesterday' | 'all' | 'custom'
type DateRange = { from: string; to: string }

const dayRangeRFC = (offsetDays: number): DateRange => {
  const base = new Date()
  const from = new Date(base.getFullYear(), base.getMonth(), base.getDate() - offsetDays, 0, 0, 0)
  const to = new Date(base.getFullYear(), base.getMonth(), base.getDate() - offsetDays, 23, 59, 59, 999)
  return { from: from.toISOString(), to: to.toISOString() }
}

function useDateRange(error: Ref<string>) {
  const datePreset = ref<DatePreset>('all')
  const fromTime = ref('')
  const toTime = ref('')
  let exactCustomRange: DateRange | undefined
  function setCustomRange(range: DateRange) {
    exactCustomRange = range
    datePreset.value = 'custom'
    fromTime.value = range.from ? toDateTimeLocal(range.from) : ''
    toTime.value = range.to ? toDateTimeLocal(range.to) : ''
  }
  const customRangeRFC = (): DateRange | null => {
    if (!fromTime.value && !toTime.value) return { from: '', to: '' }
    // 下钻传入的时间可能包含秒和毫秒。日期控件以分钟显示，手动编辑前保留查询边界。
    const fromValue =
      exactCustomRange?.from && fromTime.value === toDateTimeLocal(exactCustomRange.from)
        ? exactCustomRange.from
        : fromTime.value
    const toValue =
      exactCustomRange?.to && toTime.value === toDateTimeLocal(exactCustomRange.to) ? exactCustomRange.to : toTime.value
    const from = fromValue ? new Date(fromValue) : null
    const to = toValue ? new Date(toValue) : null
    if (from && Number.isNaN(from.getTime())) {
      error.value = '开始时间无效'
      return null
    }
    if (to && Number.isNaN(to.getTime())) {
      error.value = '结束时间无效'
      return null
    }
    if (from && to && from > to) {
      error.value = '开始时间不能晚于结束时间'
      return null
    }
    return { from: from ? from.toISOString() : '', to: to ? to.toISOString() : '' }
  }

  const resolveDateRange = (): DateRange | null => {
    if (datePreset.value === 'today') return dayRangeRFC(0)
    if (datePreset.value === 'yesterday') return dayRangeRFC(1)
    if (datePreset.value === 'all') return { from: '', to: '' }
    return customRangeRFC()
  }

  function resetRange() {
    datePreset.value = 'all'
    exactCustomRange = undefined
    fromTime.value = ''
    toTime.value = ''
  }
  return { datePreset, fromTime, toTime, setCustomRange, resetRange, resolveDateRange }
}

export function useRequestLogs(active: Ref<boolean>) {
  const route = useRoute()
  const routeValue = (key: string): string => String(route.query[key] || '')
  const dimensions = reactive(
    requestDimensions({
      type: routeValue('type') as TypeFilter,
      channel: routeValue('channel'),
      model: routeValue('model'),
      status: routeValue('status'),
      errorType: routeValue('errorType'),
      upstream: routeValue('upstream'),
      keyMask: routeValue('keyMask')
    })
  )
  const loading = ref(false)
  const error = ref('')
  const requestLogs = shallowRef<RequestLogEntry[]>([])
  const { datePreset, fromTime, toTime, setCustomRange, resetRange, resolveDateRange } = useDateRange(error)
  const searchText = ref('')
  const retriedFilter = ref('')
  const streamFilter = ref('')
  const sortField = ref<'timestamp' | 'durationMs' | 'firstTokenMs' | 'inputTokens' | 'outputTokens' | 'totalTokens'>(
    'timestamp'
  )
  const sortOrder = ref<'asc' | 'desc'>('desc')
  const page = ref(1)
  const pageSize = ref(50)
  const totalLogs = ref(0)
  const totalPages = computed(() => Math.max(1, Math.ceil(totalLogs.value / pageSize.value)))
  if (routeValue('from') || routeValue('to')) {
    setCustomRange({ from: routeValue('from'), to: routeValue('to') })
  }

  const logReads = useLatestLoad(loading)
  const loadLogs = async () => {
    const range = resolveDateRange()
    if (!range) {
      logReads.invalidate()
      return
    }
    error.value = ''
    return logReads.run(
      signal =>
        observabilityApi.getRequestLogs(
          {
            ...dimensionQuery(dimensions),
            limit: 50,
            page: page.value,
            pageSize: pageSize.value,
            from: range.from,
            to: range.to,
            q: searchText.value.trim(),
            retried: retriedFilter.value ? retriedFilter.value === 'true' : undefined,
            stream: streamFilter.value ? streamFilter.value === 'true' : undefined,
            sort: sortField.value,
            order: sortOrder.value
          },
          signal
        ),
      response => {
        requestLogs.value = response.logs || []
        totalLogs.value = response.total ?? response.logs?.length ?? 0
      },
      cause => {
        error.value = errorMessage(cause, '加载请求日志失败')
      }
    )
  }

  function resetCallFilters(filters: RequestStatsDrill = {}) {
    Object.assign(dimensions, requestDimensions(filters))
    searchText.value = ''
    retriedFilter.value = ''
    streamFilter.value = ''
  }

  function clearFilters() {
    resetRange()
    resetCallFilters()
    scheduleLoad()
  }

  function applyStatsDrill(filters: RequestStatsDrill) {
    if (filters.from || filters.to) {
      setCustomRange({ from: filters.from || '', to: filters.to || '' })
    } else {
      resetRange()
    }
    resetCallFilters(filters)
    scheduleLoad()
  }

  const filterLoad = useDebouncedAction(() => {
    if (active.value) void loadLogs()
  }, 180)
  function scheduleLoad(resetPage = true) {
    if (resetPage) page.value = 1
    filterLoad.schedule()
  }
  function resetAndLoad() {
    filterLoad.cancel()
    page.value = 1
    void loadLogs()
  }

  watch([...Object.values(toRefs(dimensions)), retriedFilter, streamFilter, sortField, sortOrder], () => scheduleLoad())
  watch(searchText, () => scheduleLoad())
  watch(datePreset, () => {
    if (datePreset.value !== 'custom') scheduleLoad()
  })
  watch([fromTime, toTime], () => {
    if (datePreset.value === 'custom') scheduleLoad()
  })
  watch([page, pageSize], () => scheduleLoad(false))
  watch(active, enabled => {
    if (enabled) scheduleLoad(false)
  })
  onMounted(() => {
    if (active.value) void loadLogs()
  })
  const filters = reactive({
    dimensions,
    datePreset,
    fromTime,
    toTime,
    searchText,
    retriedFilter,
    streamFilter,
    sortField,
    sortOrder
  })
  return {
    filters,
    page,
    pageSize,
    totalLogs,
    totalPages,
    loading,
    error,
    requestLogs,
    loadLogs,
    resetAndLoad,
    clearFilters,
    applyStatsDrill
  }
}

export type RequestLogFilters = ReturnType<typeof useRequestLogs>['filters']
