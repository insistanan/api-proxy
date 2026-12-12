import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { apiErrorText } from '@/shared/services/http'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { insightsSettings } from '@/features/insights/settings/service'
import type { ChatMember, ChatMessage, InsightJob, InsightsSettings, InsightsStatus } from '@/types/insights'

const PAGE_SIZE = 50
// 消息与运行状态每次轮询都取，成员、设置、失败任务变化很慢，每隔几次才取一遍。
const SLOW_POLL_EVERY = 6

export function mergeChatMessages(current: ChatMessage[], incoming: ChatMessage[]): ChatMessage[] {
  const byId = new Map(current.map(message => [message.id, message]))
  for (const message of incoming) byId.set(message.id, message)
  return [...byId.values()].sort((a, b) => a.id - b.id)
}

export const useGroupchatStore = defineStore('groupchat', () => {
  const auth = useAuthStore()
  const messages = ref<ChatMessage[]>([])
  const members = ref<ChatMember[]>([])
  const jobs = ref<InsightJob[]>([])
  const settings = ref<InsightsSettings>()
  const status = ref<InsightsStatus>()
  const loading = ref(false)
  const moreLoading = ref(false)
  const hasMore = ref(true)
  const error = ref('')
  let controller: AbortController | undefined
  let historyController: AbortController | undefined
  let pollCount = 0
  let pendingFullRefresh = false

  function reset() {
    controller?.abort()
    historyController?.abort()
    controller = undefined
    historyController = undefined
    pendingFullRefresh = false
    messages.value = []
    members.value = []
    jobs.value = []
    settings.value = undefined
    status.value = undefined
    error.value = ''
    hasMore.value = true
    loading.value = false
    moreLoading.value = false
    pollCount = 0
  }
  watch(() => auth.generation, reset, { flush: 'sync' })

  async function load(full: boolean) {
    if (!auth.isAuthenticated) return
    if (controller) {
      if (full) pendingFullRefresh = true
      return
    }
    const current = controller = new AbortController()
    const { signal } = current
    loading.value = true
    try {
      const after = messages.value[messages.value.length - 1]?.id
      const hasPlaceholder = messages.value.some(message => message.kind === 'drawing')
      const query: { after?: string; refresh?: string } = {}
      if (after) query.after = String(after)
      if (after && hasPlaceholder) query.refresh = '1'
      const slow = full || !settings.value
      const [page, nextStatus, people, nextSettings, failed] = await Promise.all([
        groupchat.messages(query, signal),
        insightsSettings.status(signal),
        slow ? groupchat.members(signal) : undefined,
        slow ? insightsSettings.get(signal) : undefined,
        slow ? groupchat.jobs(signal) : undefined
      ])
      signal.throwIfAborted()
      // 入群通知和新成员发言不能领先于侧栏；在发布这一批消息前补取成员。
      const memberKeys = new Set((people?.members ?? members.value).map(member => member.key))
      const membershipChanged = page.messages.some(message => message.kind === 'system' || (message.memberKey && !memberKeys.has(message.memberKey)))
      const nextPeople = membershipChanged ? await groupchat.members(signal) : people
      signal.throwIfAborted()
      if (nextPeople) members.value = nextPeople.members
      const knownIds = new Set([...messages.value, ...page.messages].map(message => message.id))
      const updates = page.updates.filter(message => knownIds.has(message.id))
      if (page.messages.length || updates.length) {
        messages.value = mergeChatMessages(messages.value, [...page.messages, ...updates])
      }
      if (!after) hasMore.value = page.messages.length === PAGE_SIZE
      status.value = nextStatus
      if (nextSettings && failed) {
        settings.value = nextSettings
        jobs.value = failed.jobs
      }
      error.value = ''
    } catch (err) {
      if (!signal.aborted) error.value = apiErrorText(err)
    } finally {
      if (current === controller) {
        controller = undefined
        loading.value = false
        if (pendingFullRefresh) {
          pendingFullRefresh = false
          void load(true)
        }
      }
    }
  }

  // 用户操作后的全量刷新。
  const refresh = () => load(true)

  // 定时轮询：多数次只取消息和状态。
  function poll() {
    pollCount++
    return load(pollCount % SLOW_POLL_EVERY === 1)
  }

  async function earlier() {
    if (moreLoading.value || !hasMore.value) return
    const current = historyController = new AbortController()
    moreLoading.value = true
    try {
      const page = await groupchat.messages({ before: String(messages.value[0]?.id || 0) }, current.signal)
      current.signal.throwIfAborted()
      messages.value = mergeChatMessages(messages.value, page.messages)
      hasMore.value = page.messages.length === PAGE_SIZE
    } catch (err) {
      if (!current.signal.aborted) error.value = apiErrorText(err)
    } finally {
      if (historyController === current) moreLoading.value = false
    }
  }

  function pause() {
    controller?.abort()
    controller = undefined
    pendingFullRefresh = false
    loading.value = false
  }

  return { messages, members, jobs, settings, status, loading, moreLoading, hasMore, error, refresh, poll, earlier, reset, pause }
})
