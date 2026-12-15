// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive } from 'vue'
import ForestCanvas from '@/features/usage-journal/forest/ForestCanvas.vue'
import manifest from '@/features/usage-journal/forest/assets/atlas.json'
import type { ForestScene, ForestTree } from '@/types/forest'
import type { Camera } from '@/features/usage-journal/forest/render/viewport'

const { draw } = vi.hoisted(() => ({ draw: vi.fn(() => false) }))
vi.mock('@/shared/theme/useTheme', () => ({ useTheme: () => ({ isDark: false }) }))
vi.mock('@/features/usage-journal/forest/render/atlas', async importOriginal => ({
  ...(await importOriginal<typeof import('@/features/usage-journal/forest/render/atlas')>()),
  loadAtlas: async () => ({ manifest, pages: [] })
}))
vi.mock('@/features/usage-journal/forest/render/scene', () => ({
  SceneRenderer: class {
    visible: ForestTree[] = []
    prepare() {}
    update() {}
    draw = draw
  }
}))
const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  draw.mockClear()
})
const tree = (id: number, x: number): ForestTree => ({
  id,
  x,
  y: 0,
  kind: 'usage',
  style: 0,
  name: '',
  variant: 0,
  planted: 0,
  accessory: '',
  condition: 'healthy',
  conditionRevision: 0,
  assetVersion: 2
})
const scene = (trees: ForestTree[]): ForestScene => ({
  revision: trees.length,
  trees,
  companions: [],
  exclusions: [],
  bounds: { forestRadius: 1000, minTreeSpacing: 40, layoutTier: 0, treeHeight: 116 },
  terrain: {
    clearingRadius: 120,
    trail: [],
    stream: [],
    streamVisible: false,
    streamWidth: 18,
    pondVisible: false,
    pond: { x: 600, y: 0 },
    pondRx: 65,
    pondRy: 42,
    landmarks: []
  }
})

type FrameCallback = Parameters<typeof requestAnimationFrame>[0]
type ResizeEntries = Parameters<ConstructorParameters<typeof ResizeObserver>[0]>[0]
async function setup() {
  const frames = new Map<number, FrameCallback>()
  let sequence = 0,
    resize!: (entries: ResizeEntries) => void
  vi.stubGlobal('requestAnimationFrame', (callback: FrameCallback) => {
    frames.set(++sequence, callback)
    return sequence
  })
  vi.stubGlobal('cancelAnimationFrame', (id: number) => frames.delete(id))
  vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: (entries: ResizeEntries) => void) {
        resize = callback
      }
      observe() {}
      disconnect() {}
    }
  )
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
    setTransform: vi.fn()
  } as unknown as CanvasRenderingContext2D)
  const props = reactive({ scene: scene([tree(1, 200), tree(2, 400)]), selected: 0, busy: false })
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({ render: () => h(ForestCanvas, props) })
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    host.remove()
  })
  const flush = async () => {
    await Promise.resolve()
    await nextTick()
    const pending = [...frames.values()]
    frames.clear()
    pending.forEach(callback => callback(performance.now()))
    await nextTick()
  }
  const size = async (width: number, height = 500) => {
    resize([{ contentRect: { width, height } }] as ResizeEntries)
    await flush()
  }
  await size(1000)
  const camera = () => ({ ...(draw.mock.calls[draw.mock.calls.length - 1] as unknown as [unknown, Camera])[1] })
  const click = async (label: string) => {
    const button = [...host.querySelectorAll<HTMLButtonElement>('button')].find(
      item => item.getAttribute('aria-label') === label || item.textContent === label
    )!
    button.click()
    await flush()
  }
  return { host, props, flush, size, camera, click }
}

describe('森林取景和显式缩放操作', () => {
  it('滚轮不缩放也不阻止页面滚动，滑杆与加减按钮更新比例', async () => {
    const env = await setup(),
      original = env.camera()
    const event = new WheelEvent('wheel', { deltaY: -200, bubbles: true, cancelable: true })
    env.host.querySelector('canvas')!.dispatchEvent(event)
    await env.flush()
    expect(event.defaultPrevented).toBe(false)
    expect(env.camera()).toEqual(original)
    const slider = env.host.querySelector<HTMLInputElement>('input[type="range"]')!
    slider.value = '100'
    slider.dispatchEvent(new Event('input'))
    await env.flush()
    expect(env.camera().zoom).toBe(4)
    expect(env.host.querySelector('output')?.textContent).toBe('400%')
    expect(env.host.querySelector<HTMLButtonElement>('[aria-label="放大森林地图"]')?.disabled).toBe(true)
    await env.click('缩小森林地图')
    expect(env.camera().zoom).toBeCloseTo(4 / 1.3)
    slider.value = '0'
    slider.dispatchEvent(new Event('input'))
    await env.flush()
    expect(env.camera().zoom).toBeCloseTo(original.zoom * 0.65)
    expect(env.camera().zoom).toBeGreaterThan(0.5)
    expect(env.host.querySelector<HTMLButtonElement>('[aria-label="缩小森林地图"]')?.disabled).toBe(true)
  })
  it('全景随新增树和窗口适配，手动缩放后保留视角，归林恢复自动适配', async () => {
    const env = await setup(),
      initial = env.camera()
    env.props.scene = scene([tree(1, -600), tree(2, 600)])
    await env.flush()
    expect(env.camera().zoom).toBeLessThan(initial.zoom)
    await env.click('放大森林地图')
    const manual = env.camera()
    env.props.scene = scene([tree(1, -900), tree(2, 900)])
    await env.flush()
    expect(env.camera()).toEqual(manual)
    await env.size(360)
    expect(env.camera()).toEqual(manual)
    await env.click('归林')
    expect(env.camera().zoom).toBeLessThan(manual.zoom)
    const narrow = env.camera()
    await env.size(1200)
    expect(env.camera().zoom).toBeGreaterThan(narrow.zoom)
  })
  it('跨档后重新取景，手动缩放不会把新布局留在屏幕外', async () => {
    const env = await setup()
    await env.click('放大森林地图')
    env.props.scene = {
      ...scene([tree(1, -800), tree(2, 800)]),
      bounds: { forestRadius: 1200, minTreeSpacing: 58, treeHeight: 102, layoutTier: 1 }
    }
    await env.flush()
    const after = env.camera()
    await env.click('归林')
    expect(env.camera()).toEqual(after)
  })
  it('保存期间禁用缩放与归林，避免写入时改变地图状态', async () => {
    const env = await setup(),
      original = env.camera()
    env.props.busy = true
    await env.flush()
    expect([...env.host.querySelectorAll<HTMLButtonElement>('button')].every(button => button.disabled)).toBe(true)
    expect(env.host.querySelector<HTMLInputElement>('input[type="range"]')?.disabled).toBe(true)
    await env.click('放大森林地图')
    expect(env.camera()).toEqual(original)
  })
})
