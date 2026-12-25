// 复盘任务轮询：同一时间只允许一个请求，结束后若期间有强制刷新则再取一次。
import type { Ref } from 'vue'
import { apiErrorText } from '@/shared/services/http'
import { insightsReview } from '@/api/insights'
import type { InsightProfile, InsightSession, ReviewReport, ReviewTask, SessionDetail } from '@/types/insights'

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

interface ReviewPollerState {
  sessions: Ref<InsightSession[]>
  tasks: Ref<ReviewTask[]>
  detail: Ref<SessionDetail | undefined>
  report: Ref<ReviewReport | undefined>
  profile: Ref<InsightProfile | undefined>
  selectedKey: Ref<string>
  detailLoading: Ref<boolean>
  pollError: Ref<string>
}

export function createReviewPoller(state: ReviewPollerState) {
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
