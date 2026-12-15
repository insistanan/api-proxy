// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import { useReadingPosition } from '@/features/insights/groupchat/useReadingPosition'
import type { ChatMessage } from '@/types/insights'

const storageKey = 'api-proxy-groupchat-reading'
const message = (id: number): ChatMessage => ({
  id,
  kind: 'text',
  roundId: 'r',
  memberKey: 'gpt',
  content: '消息',
  mediaId: '',
  visibleAt: 1,
  createdAt: 1
})
const cleanups: Array<() => void> = []
beforeEach(() => {
  localStorage.clear()
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
})
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
})
async function settle() {
  await nextTick()
  await nextTick()
  await nextTick()
}
function mount(initial: number[], earlier: () => Promise<void> = async () => {}, hasMore = () => false) {
  const messages = ref(initial.map(message))
  const scroller = ref<HTMLElement>()
  const errors = vi.fn()
  let position!: ReturnType<typeof useReadingPosition>
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({
    setup() {
      position = useReadingPosition(scroller, () => messages.value, earlier, hasMore, errors)
      return () =>
        h(
          'div',
          { ref: scroller },
          messages.value.map(item => h('div', { 'data-message-id': item.id }, item.content))
        )
    }
  })
  app.mount(host)
  const element = scroller.value!
  let top = 0
  Object.defineProperties(element, {
    clientHeight: { get: () => 200 },
    scrollHeight: { get: () => messages.value.length * 100 },
    scrollTop: {
      get: () => top,
      set: value => {
        top = Math.max(0, Math.min(value, element.scrollHeight - 200))
      }
    }
  })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    if (this === element) return { top: 0, bottom: 200 } as ReturnType<HTMLElement['getBoundingClientRect']>
    const index = messages.value.findIndex(item => item.id === Number(this.dataset.messageId))
    return { top: index * 100 - top, bottom: (index + 1) * 100 - top } as ReturnType<
      HTMLElement['getBoundingClientRect']
    >
  })
  let mounted = true
  const unmount = () => {
    if (mounted) app.unmount()
    mounted = false
    host.remove()
  }
  cleanups.push(unmount)
  return { messages, position, element, unmount, errors }
}

it('重进页面恢复阅读锚点；阅读旧消息时新增消息只增加未读数', async () => {
  localStorage.setItem(storageKey, JSON.stringify({ anchor: 2, offset: -20, read: 3 }))
  const first = mount([1, 2, 3, 4, 5])
  await settle()
  expect(first.element.scrollTop).toBe(120)
  expect(first.position.unread.value).toBe(1)
  first.messages.value.push(message(6))
  await settle()
  expect(first.element.scrollTop).toBe(120)
  expect(first.position.unread.value).toBe(2)
  first.unmount()
  const second = mount([1, 2, 3, 4, 5, 6])
  await settle()
  expect(second.element.scrollTop).toBe(120)
  second.position.bottom()
  expect(second.element.scrollTop).toBe(400)
  expect(second.position.unread.value).toBe(0)
})

it('补取历史后恢复锚点，认证重置能作废尚未完成的恢复', async () => {
  localStorage.setItem(storageKey, JSON.stringify({ anchor: 2, offset: 0, read: 3 }))
  let finish!: () => void
  const earlier = vi.fn(
    () =>
      new Promise<void>(resolve => {
        finish = resolve
      })
  )
  const view = mount([5, 6, 7], earlier, () => true)
  await settle()
  expect(earlier).toHaveBeenCalledOnce()
  view.position.reset()
  view.messages.value = []
  finish()
  await settle()
  view.messages.value = [message(10), message(11), message(12)]
  await settle()
  expect(view.element.scrollTop).toBe(100)
  expect(view.position.unread.value).toBe(0)
  expect(view.errors).not.toHaveBeenCalled()
})

it('锚点不在首页时自动翻页补取，仍停在保存的位置', async () => {
  localStorage.setItem(storageKey, JSON.stringify({ anchor: 2, offset: -10, read: 3 }))
  const earlier = vi.fn(async () => {
    view.messages.value = [1, 2, 3, 4, 5, 6].map(message)
  })
  const view = mount([5, 6], earlier, () => true)
  await settle()
  expect(earlier).toHaveBeenCalledOnce()
  expect(view.element.scrollTop).toBe(110)
})
