// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import { Position, type Edge } from '@xyflow/vue'
import PromptChainCanvas from '@/features/extensions/prompts/components/PromptChainCanvas.vue'
import { card, link, toChain, type CardNode } from '@/features/extensions/prompts/utils/promptChain'

const cleanups: (() => void)[] = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

async function mountCanvas() {
  // jsdom 没有布局引擎，提供端口几何和命中位置，保留真实的 VueFlow 事件和双向绑定。
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  )
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(900)
  vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(600)
  const host = document.createElement('div')
  document.body.appendChild(host)
  const nodes = ref<CardNode[]>(
    ['a', 'b', 'c', 'd'].map(
      (id, i): CardNode => ({
        ...card({ id, x: i < 2 ? 0 : 400, y: (i % 2) * 240, title: '', content: id }),
        measured: { width: 288, height: 192 },
        handles: [
          { id: null, type: 'source', position: Position.Right, x: 288, y: 96 },
          { id: null, type: 'target', position: Position.Left, x: 0, y: 96 }
        ]
      })
    )
  )
  const edges = ref<Edge[]>([])
  const key = ref(0)
  const app = createApp({
    render: () =>
      h(PromptChainCanvas, {
        key: key.value,
        nodes: nodes.value,
        edges: edges.value,
        busy: false,
        'onUpdate:nodes': (value: CardNode[]) => {
          nodes.value = value
        },
        'onUpdate:edges': (value: Edge[]) => {
          edges.value = value
        }
      })
  })
  app.mount(host)
  const original = Object.getOwnPropertyDescriptor(document, 'elementFromPoint')
  let hit: HTMLElement = document.body
  Object.defineProperty(document, 'elementFromPoint', { configurable: true, value: () => hit })
  cleanups.push(() => {
    app.unmount()
    host.remove()
    if (original) Object.defineProperty(document, 'elementFromPoint', original)
    else Reflect.deleteProperty(document, 'elementFromPoint')
  })
  await nextTick()
  async function connect(source: string, target: string) {
    const from = host.querySelector<HTMLElement>(`[data-nodeid="${source}"].source`)!
    hit = host.querySelector<HTMLElement>(`[data-nodeid="${target}"].target`)!
    from.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    document.dispatchEvent(new MouseEvent('mousemove', { clientX: 400, clientY: 96 }))
    document.dispatchEvent(new MouseEvent('mouseup', { clientX: 400, clientY: 96 }))
    await nextTick()
  }
  function snapshot() {
    return toChain('分支', nodes.value, edges.value).edges
  }
  async function reopen() {
    edges.value = snapshot().map(link)
    key.value++
    await nextTick()
  }
  return { connect, snapshot, reopen }
}

describe('提示词链画布', () => {
  it('拖线松手后保留连线，回显时不丢边', async () => {
    const canvas = await mountCanvas()
    await canvas.connect('a', 'c')
    const expected = [{ source: 'a', target: 'c' }]
    expect(canvas.snapshot()).toEqual(expected)
    await canvas.reopen()
    expect(canvas.snapshot()).toEqual(expected)
  })
})
