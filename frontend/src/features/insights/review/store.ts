import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { insightsReview } from '@/features/insights/review/service'
import { insightsSettings } from '@/features/insights/settings/service'
import type { InsightSession, SessionDetail, ReviewReport, ReviewTask, InsightProfile, InsightsStatus } from '@/types/insights'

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
  let listController: AbortController | undefined
  let detailController: AbortController | undefined
  let statusController: AbortController | undefined
  let pollController: AbortController | undefined
  let pollAgain = false

  function pause() {
    pollController?.abort()
    pollController = undefined
    pollAgain = false
  }

  function reset() {
    listController?.abort()
    detailController?.abort()
    statusController?.abort()
    pause()
    listController = undefined
    detailController = undefined
    statusController = undefined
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
    loading.value = false
    detailLoading.value = false
  }
  watch(() => auth.generation, reset, { flush: 'sync' })

  async function load(more = false) {
    listController?.abort()
    const current = listController = new AbortController()
    loading.value = true
    error.value = ''
    try {
      const page = await insightsReview.sessions({ search: search.value, filter: filter.value, cursor: more ? cursor.value : '' }, current.signal)
      current.signal.throwIfAborted()
      sessions.value = more ? [...sessions.value, ...page.sessions] : page.sessions
      cursor.value = page.nextCursor
    } catch (err) {
      if (!current.signal.aborted) error.value = apiErrorText(err)
    } finally {
      if (current === listController) loading.value = false
    }
  }

  async function loadStatus() {
    if (!auth.isAuthenticated) return
    statusController?.abort()
    const current = statusController = new AbortController()
    const generation = auth.generation
    statusError.value = ''
    try {
      const next = await insightsSettings.status(current.signal)
      current.signal.throwIfAborted()
      if (generation !== auth.generation) return
      extraction.value = next.extraction
    } catch (err) {
      if (!current.signal.aborted && generation === auth.generation) statusError.value = apiErrorText(err)
    } finally {
      if (current === statusController) statusController = undefined
    }
  }

  async function select(key: string, filtered = false) {
    detailController?.abort()
    const current = detailController = new AbortController()
    const sameSession = key !== '' && key === selectedKey.value && detail.value?.session.key === key
    selectedKey.value = key
    if (!sameSession) {
      detail.value = undefined
      report.value = undefined
      detailLoading.value = !!key
    }
    detailError.value = ''
    if (!key) return
    try {
      const loaded = await insightsReview.session(key, filtered, current.signal)
      current.signal.throwIfAborted()
      detail.value = loaded
      if (!sameSession) {
        try {
          const next = await insightsReview.report(key, current.signal)
          current.signal.throwIfAborted()
          report.value = next
        } catch (err) {
          if (!(err instanceof ApiError && err.status === 404)) throw err
        }
      }
    } catch (err) {
      if (!current.signal.aborted) detailError.value = apiErrorText(err)
    } finally {
      if (current === detailController) detailLoading.value = false
    }
  }

  async function poll(force = false) {
    if (pollController) {
      if (force) pollAgain = true
      return
    }
    const current = pollController = new AbortController()
    try {
      const [queue, nextProfile] = await Promise.all([insightsReview.tasks(current.signal), insightsReview.profile(current.signal)])
      current.signal.throwIfAborted()
      const newestCompleted = queue.tasks.find(task => task.sessionKey === selectedKey.value && task.status === 'completed')
      const completed = newestCompleted && newestCompleted.id !== report.value?.taskId
      tasks.value = queue.tasks
      profile.value = nextProfile
      pollError.value = ''
      markReviewedSessions(sessions.value, queue.tasks)
      if (completed && !detailLoading.value) {
        const key = selectedKey.value
        const loaded = await readCompletedReview(key, detail.value, current.signal)
        if (key === selectedKey.value) {
          [report.value, detail.value] = loaded
          sessions.value = sessions.value.map(session => session.key === key ? loaded[1].session : session)
        }
      }
    } catch (err) {
      if (!current.signal.aborted) pollError.value = apiErrorText(err)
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

  return { sessions, tasks, extraction, detail, report, profile, cursor, search, filter, selectedKey, loading, detailLoading, error, pollError, statusError, detailError, load, loadStatus, select, poll, reset, pause }
})
