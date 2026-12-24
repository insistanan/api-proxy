import { computed, nextTick, onMounted, ref, shallowRef, toRef, watch, type Ref } from 'vue'
import { HISTORY_MESSAGE_PAGE_SIZE, HISTORY_REFRESH_MS, localHistory } from '@/api/local-sessions'
import { turnPosition } from '@/features/clients/history/historyReader'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { HistoryPage } from '@/types/agent-history'

type Placement = 'open' | 'start' | 'end' | 'preserve' | 'background'

export function followingAtBottom(wasFollowing: boolean, isLastPage: boolean, gap: number) {
  if (!isLastPage || gap >= 80) return false
  return gap < 40 || wasFollowing
}

// 消息位置是整份记录中的下标。跨页时第一条可能仍属于上一页开始的轮次。
export function turnAt(turns: HistoryPage['turns'], index: number) {
  return turns[turnPosition(turns, index)]?.index ?? -1
}

export function useHistoryPages(key: string, reader: Ref<HTMLElement | undefined>) {
  const auth = useAuthStore()
  const page = shallowRef<HistoryPage>()
  const loading = ref(false)
  const error = ref('')
  const isFollowing = ref(false)
  const newMessages = ref(0)
  const hasChanged = ref(false)
  const activeTurnIndex = ref(-1)
  const reads = useLatestLoad(loading)
  const end = computed(() => (page.value ? page.value.offset + page.value.messages.length : 0))
  let jumpPosition: number | undefined

  function onScroll(resetJump = false) {
    const element = reader.value
    const current = page.value
    if (!element || !current) return
    const gap = element.scrollHeight - element.scrollTop - element.clientHeight
    isFollowing.value = followingAtBottom(isFollowing.value, end.value === current.total, gap)
    if (!resetJump && jumpPosition === element.scrollTop) return
    jumpPosition = undefined
    const viewport = element.getBoundingClientRect()
    let first = -1
    for (const item of element.querySelectorAll<HTMLElement>('[data-message-index]')) {
      const rect = item.getBoundingClientRect()
      if (rect.bottom <= viewport.top) continue
      if (rect.top >= viewport.bottom) break
      const index = Number(item.dataset.messageIndex)
      if (first === -1) first = index
      if (turnAt(current.turns, index) === index) {
        activeTurnIndex.value = index
        return
      }
    }
    activeTurnIndex.value = turnAt(current.turns, first)
  }

  function revealMessage(index: number) {
    const element = reader.value
    const target = element?.querySelector<HTMLElement>(`[data-message-index="${index}"]`)
    if (!element || !target || !page.value) return
    element.scrollTop += target.getBoundingClientRect().top - element.getBoundingClientRect().top
    // 末尾的消息无法顶对齐，保留所点轮次直至用户继续滚动。
    jumpPosition = element.scrollTop
    activeTurnIndex.value = turnAt(page.value.turns, index)
    onScroll()
  }

  async function loadPage(offset: number, placement: Placement = 'start') {
    const background = placement === 'background'
    const requestedOffset = placement === 'preserve' && isFollowing.value ? -1 : offset
    let applied = false
    await reads.run(
      signal => localHistory.messages(key, requestedOffset, signal),
      async (result, signal) => {
        const previous = page.value
        error.value = ''
        if (background && previous) {
          newMessages.value = Math.max(0, result.total - previous.total)
          hasChanged.value = previous.revision !== result.revision
          if (!hasChanged.value || !isFollowing.value) return
        }
        const position = reader.value?.scrollTop ?? 0
        const atEnd =
          placement === 'open' || (!previous && placement !== 'end')
            ? result.total > HISTORY_MESSAGE_PAGE_SIZE
            : placement === 'end' || background || (placement === 'preserve' && isFollowing.value)
        page.value = result
        hasChanged.value = false
        newMessages.value = 0
        jumpPosition = undefined
        await nextTick()
        if (signal.aborted || !reader.value) return
        const element = reader.value
        element.scrollTop = atEnd
          ? Math.max(0, element.scrollHeight - element.clientHeight)
          : placement === 'preserve'
            ? position
            : 0
        isFollowing.value = atEnd
        onScroll()
        applied = true
      },
      cause => {
        error.value = apiErrorText(cause)
      },
      background
    )
    return applied
  }

  const poll = useAutoRefresh(
    async () => {
      if (auth.isAuthenticated) await loadPage(-1, 'background')
    },
    toRef(reads.inFlight),
    HISTORY_REFRESH_MS
  )
  onMounted(() => {
    void loadPage(-1, 'open')
    poll.start()
  })
  watch(
    () => auth.requestSignal,
    () => {
      poll.stop()
      reads.invalidate()
      page.value = undefined
    },
    { flush: 'sync' }
  )

  return { page, end, error, loading, activeTurnIndex, newMessages, hasChanged, loadPage, onScroll, revealMessage }
}
