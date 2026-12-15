// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import ForestPanel from '@/features/usage-journal/forest/ForestPanel.vue'
import { forestApi, useForest } from '@/features/usage-journal/forest/store'
import type { ForestScene, ForestTree, ForestWorld } from '@/types/forest'

vi.mock('@/shared/composables/useToast', () => ({ useToast: () => ({ showToast: vi.fn() }) }))
vi.mock('@/shared/components/overlay/ConfirmDialog.vue', () => ({
  default: {
    props: ['modelValue', 'message'],
    emits: ['confirm', 'update:modelValue'],
    template:
      '<div v-if="modelValue" data-confirm><span>{{ message }}</span><button data-accept @click="$emit(\'confirm\')">放弃</button><button data-cancel @click="$emit(\'update:modelValue\', false)">取消</button></div>'
  }
}))
vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: { props: ['modelValue'], template: '<div v-if="modelValue"><slot /></div>' }
}))
vi.mock('@/features/usage-journal/forest/ForestPreview.vue', () => ({ default: { template: '<span />' } }))
vi.mock('@/features/usage-journal/forest/ForestCanvas.vue', () => ({
  default: {
    props: ['scene', 'preview', 'busy'],
    emits: ['select', 'place', 'commit', 'cancel'],
    template:
      '<div><output data-preview>{{ preview?.name }}</output><button v-for="tree in scene.trees" :key="tree.id" :data-tree="tree.id" :disabled="busy" @click="$emit(\'select\', tree)">选树</button><button data-empty :disabled="busy" @click="$emit(\'select\')">空白</button><button data-place-invalid @click="$emit(\'place\', {x:300,y:0})">无效落点</button><button data-place @click="$emit(\'place\', {x:500,y:100})">落点</button><button data-commit @click="$emit(\'commit\')">拖动松手</button><button data-cancel-move @click="$emit(\'cancel\')">Esc</button></div>',
    setup: (_: unknown, { expose }: { expose: (value: unknown) => void }) => {
      expose({ flyTo: vi.fn(), focus: vi.fn() })
    }
  }
}))
const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
})
async function settle() {
  for (let i = 0; i < 15; i++) {
    await Promise.resolve()
    await nextTick()
  }
}
async function setup(equip = false) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const forest = useForest()
  const trees = [1, 2].map(
    id =>
      ({
        id,
        kind: 'usage',
        style: 0,
        name: `树${id}`,
        x: id * 100 + 100,
        y: 0,
        variant: 0,
        planted: 1,
        accessory: '',
        condition: 'healthy',
        conditionRevision: 0,
        assetVersion: 2
      }) as ForestTree
  )
  forest.scene = {
    revision: 1,
    trees,
    companions: [],
    exclusions: [],
    bounds: { forestRadius: 600, minTreeSpacing: 40 }
  } as unknown as ForestScene
  forest.world = {
    revision: 1,
    level: 30,
    counts: { usage: 2, focus: 0, rest: 0 },
    ornaments: [{ id: 'ribbon', name: '风的蝴蝶结', category: 'accessory', owned: true }],
    ecology: {
      damaged: 0,
      destroyed: 0,
      repairCost: { wood: 1, seeds: 0, dew: 1 },
      replantCost: { wood: 1, seeds: 1, dew: 0 }
    },
    resources: { wood: 20, seeds: 20, dew: 20 }
  } as unknown as ForestWorld
  const load = vi.spyOn(forest, 'load').mockResolvedValue(forest.world)
  vi.spyOn(forest, 'loadScene').mockResolvedValue(forest.scene)
  const edit = vi.spyOn(forestApi, 'treeEdit').mockResolvedValue(null)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/usage-journal',
        component: { setup: () => () => h(ForestPanel, { targetTree: 0, timeZone: 'Asia/Shanghai' }) }
      }
    ]
  })
  await router.push(`/usage-journal?tab=forest${equip ? '&equip=ribbon' : ''}`)
  await router.isReady()
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({ render: () => h(RouterView) })
  app.use(pinia)
  app.use(router)
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    disposePinia(pinia)
    host.remove()
  })
  await settle()
  const click = async (selector: string) => {
    host.querySelector<HTMLElement>(selector)!.click()
    await settle()
  }
  const rename = async (name: string) => {
    const input = host.querySelector<HTMLInputElement>('input')!
    input.value = name
    input.dispatchEvent(new Event('input'))
    await nextTick()
  }
  await click('[data-tree="1"]')
  return { host, forest, router, edit, load, click, rename }
}
describe('森林编辑与路由保护', () => {
  it('待照料循环定位受损和残桩，重种提交原树，佩戴取消清除 query', async () => {
    const env = await setup(true)
    const recover = vi.spyOn(forestApi, 'recover').mockResolvedValue(null)
    env.forest.scene = {
      ...env.forest.scene!,
      trees: env.forest.scene!.trees.map((tree, i) => ({ ...tree, condition: i ? 'destroyed' : 'damaged' }))
    }
    env.forest.world!.ecology.damaged = 1
    env.forest.world!.ecology.destroyed = 1
    await settle()
    const clickText = async (text: string) => {
      ;[...env.host.querySelectorAll('button')].find(button => button.textContent?.includes(text))!.click()
      await settle()
    }
    await clickText('取消佩戴')
    await clickText('放弃')
    await vi.waitFor(() => expect(env.router.currentRoute.value.query.equip).toBeUndefined())
    await clickText('棵待照料')
    expect(env.host.querySelector('input')?.value).toBe('树1')
    await clickText('棵待照料')
    expect(env.host.querySelector('input')?.value).toBe('树2')
    await clickText('重新种下')
    expect(recover).toHaveBeenCalledWith(
      expect.objectContaining({ id: 2, x: 300, y: 0, style: 0, condition: 'destroyed' })
    )
    expect(env.host.querySelector('aside')).toBeNull()
  })
  it('换位阻止非法坐标，失败保留落点，成功只提交位置；Esc 不写入', async () => {
    const env = await setup()
    const startMove = async () => {
      ;[...env.host.querySelectorAll('button')].find(button => button.textContent === '换个位置')!.click()
      await settle()
    }
    await startMove()
    await env.click('[data-cancel-move]')
    expect(env.edit).not.toHaveBeenCalled()
    await startMove()
    await env.click('[data-place-invalid]')
    await env.click('[data-commit]')
    expect(env.edit).not.toHaveBeenCalled()
    expect(env.host.textContent).toContain('离另一棵树太近')
    await env.click('[data-place]')
    env.edit.mockRejectedValueOnce(new Error('保存位置失败'))
    await env.click('[data-commit]')
    expect(env.host.textContent).toContain('保存位置失败')
    expect(env.host.textContent).toContain('确认放置')
    await env.click('[data-commit]')
    expect(env.edit).toHaveBeenLastCalledWith(1, { x: 500, y: 100 })
    expect(env.host.querySelector('aside')).not.toBeNull()
  })
  it('切树、点空白和页签切换均保护草稿，取消不丢修改', async () => {
    const env = await setup()
    await env.rename('未保存的新名字')
    await env.click('[data-tree="2"]')
    expect(env.host.querySelector('[data-confirm]')).not.toBeNull()
    await env.click('[data-cancel]')
    expect(env.host.querySelector('input')?.value).toBe('未保存的新名字')
    await env.click('[data-empty]')
    await env.click('[data-cancel]')
    const navigation = env.router.replace('/usage-journal?tab=shop')
    await settle()
    await env.click('[data-cancel]')
    await navigation
    expect(env.router.currentRoute.value.query.tab).toBe('forest')
    await env.click('[data-tree="2"]')
    await env.click('[data-accept]')
    expect(env.host.querySelector('input')?.value).toBe('树2')
  })
  it('保存失败保留草稿，提交成功而刷新失败不被旧场景覆盖，也不重发写请求', async () => {
    const env = await setup()
    await env.rename('新名字')
    env.edit.mockRejectedValueOnce(new Error('写入失败'))
    env.host.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await settle()
    expect(env.host.textContent).toContain('写入失败')
    expect(env.host.querySelector('input')?.value).toBe('新名字')
    env.load.mockRejectedValueOnce(new Error('刷新断网'))
    env.host.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await settle()
    expect(env.host.textContent).toContain('已保存，刷新失败：刷新断网')
    expect(env.host.querySelector('input')?.value).toBe('新名字')
    expect(env.edit).toHaveBeenCalledTimes(2)
    expect(env.host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true)
  })
  it('商城选树预览后成功保存才清除 equip，写入期间锁定编辑与地图', async () => {
    const env = await setup(true)
    let resolve!: (value: null) => void
    env.edit.mockReturnValueOnce(
      new Promise(done => {
        resolve = done
      })
    )
    env.host.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await settle()
    expect(env.host.querySelector('fieldset')?.disabled).toBe(true)
    expect(env.host.querySelector<HTMLButtonElement>('[data-tree="2"]')?.disabled).toBe(true)
    expect(env.router.currentRoute.value.query.equip).toBe('ribbon')
    resolve(null)
    await settle()
    expect(env.edit).toHaveBeenCalledWith(1, { name: '树1', style: 0, accessory: 'ribbon' })
    await vi.waitFor(() => expect(env.router.currentRoute.value.query.equip).toBeUndefined())
    expect(env.host.querySelector('[data-confirm]')).toBeNull()
  })
})
