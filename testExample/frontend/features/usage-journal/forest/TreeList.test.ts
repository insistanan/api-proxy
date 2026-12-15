// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import TreeList from '@/features/usage-journal/forest/TreeList.vue'
import type { ForestTree } from '@/types/forest'
const cleanups: Array<() => void> = []
afterEach(() => cleanups.splice(0).forEach(fn => fn()))
describe('树木替代入口', () => {
  it('组合树名、类型、饰品和待照料条件，并把定位目标交给地图', async () => {
    const trees = [
      { id: 1, kind: 'usage', style: 0, name: '门前橡树', accessory: 'ribbon', condition: 'damaged' },
      { id: 2, kind: 'focus', style: 0, name: '银叶朋友', accessory: '', condition: 'healthy' },
      { id: 3, kind: 'usage', style: 0, name: '林边橡树', accessory: '', condition: 'destroyed' }
    ] as ForestTree[]
    let selected: ForestTree | undefined
    const host = document.createElement('div')
    document.body.append(host)
    const app = createApp({
      render: () =>
        h(TreeList, {
          trees,
          accessories: [{ id: 'ribbon', name: '丝带' }] as never,
          onSelect: tree => {
            selected = tree
          }
        })
    })
    app.mount(host)
    cleanups.push(() => {
      app.unmount()
      host.remove()
    })
    const search = host.querySelector('input')!
    search.value = '橡树'
    search.dispatchEvent(new Event('input'))
    await nextTick()
    expect(host.textContent).toContain('找到 2 棵树')
    const selects = host.querySelectorAll('select')
    selects[0].value = 'usage'
    selects[0].dispatchEvent(new Event('change'))
    selects[1].value = 'ribbon'
    selects[1].dispatchEvent(new Event('change'))
    host.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
    await nextTick()
    expect(host.textContent).toContain('找到 1 棵树')
    host.querySelector<HTMLButtonElement>('button')!.click()
    expect(selected?.id).toBe(1)
    selects[1].value = 'none'
    selects[1].dispatchEvent(new Event('change'))
    await nextTick()
    expect(host.textContent).toContain('林边橡树')
    expect(host.textContent).not.toContain('门前橡树')
  })
})
