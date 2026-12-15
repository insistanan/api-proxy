import { defineStore } from 'pinia'
import { ref, watch, type Ref } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { insightsReview } from '@/features/insights/review/service'
import { insightsSettings } from '@/features/insights/settings/service'
import type {
  InsightSession,
  SessionDetail,
  ReviewReport,
  ReviewTask,
  InsightProfile,
  InsightsStatus
} from '@/types/insights'

async function readCompletedReview(key: string, previous: SessionDetail | undefined, signal: AbortSignal) {
  const result = await Promise.all([
    insightsReview.report(key, signal),
    insightsReview.session(key, previous?.turns.some(turn => !!turn.filtered?.length) ?? false, signal)
  ])
  signal.throwIfAborted()
  return result
}

function markReviewedSessions(sessions: InsightSession[], tasks: ReviewTask[]) {
  const reported = new Set(tasks.filter(task => task.status === 'completed').map(task => task.sessionKey))
  for (const session of sessions) if (!session.hasReport && reported.has(session.key)) session.hasReport = true
}

function createReviewPoller(state: {
  sessions: Ref<InsightSession[]>
  tasks: Ref<ReviewTask[]>
  detail: Ref<SessionDetail | undefined>
  report: Ref<ReviewReport | undefined>
  profile: Ref<InsightProfile | undefined>
  selectedKey: Ref<string>
  detailLoading: Ref<boolean>
  pollError: Ref<string>
}) {
  let pollController: AbortController | undefined
  let pollAgain = false

  function pause() {
    pollController?.abort()
    pollController = undefined
    pollAgain = false
  }

  async function poll(force = false) {
    if (pollController) {
      if (force) pollAgain = true
      return
    }
    const current = (pollController = new AbortController())
    try {
      const [queue, nextProfile] = await Promise.all([
        insightsReview.tasks(current.signal),
        insightsReview.profile(current.signal)
      ])
      current.signal.throwIfAborted()
      const newestCompleted = queue.tasks.find(
        task => task.sessionKey === state.selectedKey.value && task.status === 'completed'
      )
      const completed = newestCompleted && newestCompleted.id !== state.report.value?.taskId
      state.tasks.value = queue.tasks
      state.profile.value = nextProfile
      state.pollError.value = ''
      markReviewedSessions(state.sessions.value, queue.tasks)
      if (completed && !state.detailLoading.value) {
        const key = state.selectedKey.value
        const loaded = await readCompletedReview(key, state.detail.value, current.signal)
        if (key === state.selectedKey.value) {
          ;[state.report.value, state.detail.value] = loaded
          state.sessions.value = state.sessions.value.map(session =>
            session.key === key ? loaded[1].session : session
          )
        }
      }
    } catch (err) {
      if (!current.signal.aborted) state.pollError.value = apiErrorText(err)
    } finally {
      if (current === pollController) {
        pollController = undefined
        if (pollAgain) {
          pollAgain = false
          void poll()
        }
      }
    }
  }

  return { poll, pause }
}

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
    selectedKey,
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
