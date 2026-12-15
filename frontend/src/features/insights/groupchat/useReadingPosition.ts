import { computed, nextTick, onBeforeUnmount, ref, watch, type Ref } from 'vue'
import type { ChatMessage } from '@/types/insights'

const storageKey = 'api-proxy-groupchat-reading'
interface ReadingPosition {
  anchor: number
  offset: number
  read: number
}

export function useReadingPosition(
  scroller: Ref<HTMLElement | undefined>,
  messages: () => ChatMessage[],
  earlier: () => Promise<void>,
  hasMore: () => boolean,
  reportError: (message: string) => void
) {
  const read = ref(0)
  const nearBottom = ref(false)
  const ready = ref(false)
  let restoring = false
  let disposed = false
  let generation = 0
  let saved: ReadingPosition | undefined
  try {
    const raw = localStorage.getItem(storageKey)
    if (raw) {
      const value = JSON.parse(raw)
      if (
        !Number.isSafeInteger(value.anchor) ||
        value.anchor < 1 ||
        !Number.isFinite(value.offset) ||
        !Number.isSafeInteger(value.read) ||
        value.read < 0
      )
        throw new Error('阅读位置格式无效')
      saved = value
      read.value = value.read
    }
  } catch (error) {
    reportError(`恢复阅读位置失败：${String(error)}`)
  }
  const unread = computed(() => messages().filter(message => message.id > read.value).length)

  function track() {
    const element = scroller.value
    if (!element || !ready.value || restoring || document.hidden) return
    const bounds = element.getBoundingClientRect()
    const items = [...element.querySelectorAll<HTMLElement>('[data-message-id]')]
    const visible = items.filter(
      item => item.getBoundingClientRect().bottom > bounds.top && item.getBoundingClientRect().top < bounds.bottom
    )
    nearBottom.value = element.scrollHeight - element.scrollTop - element.clientHeight < 32
    for (const item of visible) read.value = Math.max(read.value, Number(item.dataset.messageId))
    if (nearBottom.value) read.value = messages()[messages().length - 1]?.id ?? read.value
    const anchor = visible[0]
    if (!anchor) return
    saved = {
      anchor: Number(anchor.dataset.messageId),
      offset: anchor.getBoundingClientRect().top - bounds.top,
      read: read.value
    }
    try {
      localStorage.setItem(storageKey, JSON.stringify(saved))
    } catch (error) {
      reportError(`保存阅读位置失败：${String(error)}`)
    }
  }

  function bottom() {
    const element = scroller.value
    if (!element) return
    element.scrollTop = element.scrollHeight
    nearBottom.value = true
    track()
  }

  async function restore() {
    if (ready.value || restoring || !messages().length || !scroller.value) return
    const current = generation
    const position = saved
    restoring = true
    try {
      while (position && messages()[0]?.id > position.anchor && hasMore() && !disposed) {
        const first = messages()[0].id
        await earlier()
        if (disposed || current !== generation) return
        if (messages()[0]?.id === first) break
      }
      await nextTick()
      if (disposed || current !== generation) return
      const element = scroller.value
      const target = position && element?.querySelector<HTMLElement>(`[data-message-id="${position.anchor}"]`)
      ready.value = true
      if (element && target && position) {
        element.scrollTop += target.getBoundingClientRect().top - element.getBoundingClientRect().top - position.offset
      } else if (element) {
        element.scrollTop = position ? 0 : element.scrollHeight
      }
    } finally {
      if (current === generation) restoring = false
    }
    track()
  }

  watch(
    [() => scroller.value, () => messages()[messages().length - 1]?.id],
    async () => {
      if (!ready.value) {
        await restore()
        return
      }
      const current = generation
      const follow = nearBottom.value
      await nextTick()
      if (!disposed && current === generation && follow && !document.hidden) bottom()
    },
    { immediate: true, flush: 'post' }
  )

  function reset() {
    generation++
    restoring = false
    saved = undefined
    read.value = 0
    ready.value = false
    nearBottom.value = false
    try {
      localStorage.removeItem(storageKey)
    } catch (error) {
      reportError(`清除阅读位置失败：${String(error)}`)
    }
  }
  onBeforeUnmount(() => {
    track()
    disposed = true
  })
  return { unread, nearBottom, track, bottom, reset }
}
