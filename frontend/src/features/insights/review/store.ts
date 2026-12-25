import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { insightsReview, insightsSettings } from '@/api/insights'
import type {
  InsightSession,
  SessionDetail,
  ReviewReport,
  ReviewTask,
  InsightProfile,
  InsightsStatus
} from '@/types/insights'
import { createReviewPoller } from '@/features/insights/review/poll'

export const useInsightsReviewStore = defineStore('insights-review', () => {
  const auth = useAuthStore()
  const sessions = ref<InsightSession[]>([])
  const tasks = ref<ReviewTask[]>([])
  const extraction = ref<InsightsStatus['extraction']>()
  const detail = ref<SessionDetail>()
  const report = ref<ReviewReport>()
  const profile = ref<InsightProfile>()
  const cursor = ref('')
  const search = ref('')
  const filter = ref('all')
  const selectedKey = ref('')
  const loading = ref(false)
  const detailLoading = ref(false)
  const error = ref('')
  const pollError = ref('')
  const statusError = ref('')
  const detailError = ref('')
  const listReads = useLatestLoad(loading)
  const detailReads = useLatestLoad(detailLoading)
  const statusReads = useLatestLoad()
  const { poll, pause } = createReviewPoller({
    sessions,
    tasks,
    detail,
    report,
    profile,
    selectedKey,
    detailLoading,
    pollError
  })

  function reset() {
    listReads.invalidate()
    detailReads.invalidate()
    statusReads.invalidate()
    pause()
    sessions.value = []
    tasks.value = []
    detail.value = undefined
    report.value = undefined
    profile.value = undefined
    extraction.value = undefined
    cursor.value = ''
    selectedKey.value = ''
    error.value = ''
    pollError.value = ''
    statusError.value = ''
    detailError.value = ''
  }
  watch(() => auth.generation, reset, { flush: 'sync' })

  function load(more = false) {
    error.value = ''
    return listReads.run(
      signal =>
        insightsReview.sessions(
          { search: search.value, filter: filter.value, cursor: more ? cursor.value : '' },
          signal
        ),
      page => {
        sessions.value = more ? [...sessions.value, ...page.sessions] : page.sessions
        cursor.value = page.nextCursor
      },
      err => {
        error.value = apiErrorText(err)
      }
    )
  }

  async function loadStatus() {
    if (!auth.isAuthenticated) return
    statusError.value = ''
    return statusReads.run(
      signal => insightsSettings.status(signal),
      next => {
        extraction.value = next.extraction
      },
      err => {
        statusError.value = apiErrorText(err)
      }
    )
  }

  async function select(key: string, filtered = false) {
    detailReads.invalidate(false)
    const sameSession = key !== '' && key === selectedKey.value && detail.value?.session.key === key
    selectedKey.value = key
    if (!sameSession) {
      detail.value = undefined
      report.value = undefined
      detailLoading.value = !!key
    }
    detailError.value = ''
    if (!key) return
    return detailReads.run(
      signal => insightsReview.session(key, filtered, signal),
      async (loaded, signal) => {
        detail.value = loaded
        if (!sameSession) {
          try {
            const next = await insightsReview.report(key, signal)
            signal.throwIfAborted()
            report.value = next
          } catch (err) {
            if (!(err instanceof ApiError && err.status === 404)) throw err
          }
        }
      },
      err => {
        detailError.value = apiErrorText(err)
      },
      true
    )
  }

  return {
    sessions,
    tasks,
    extraction,
    detail,
    report,
    profile,
    cursor,
    search,
    filter,
    loading,
    detailLoading,
    error,
    pollError,
    statusError,
    detailError,
    load,
    loadStatus,
    select,
    poll,
    reset,
    pause
  }
})
