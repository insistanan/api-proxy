// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, shallowRef, type Component } from 'vue'
import Select from '@/shared/ui/select/Select.vue'

function mountSelect(items: unknown[], initial: unknown, props: Record<string, boolean> = {}) {
  // jsdom 不实现滚动，菜单的挂载、选择和事件处理仍使用真实组件。
  HTMLElement.prototype.scrollIntoView = vi.fn()
  const model = shallowRef(initial)
  const host = document.body.appendChild(document.createElement('div'))
  const app = createApp(() =>
    h(Select as Component, {
      items,
      ...props,
      modelValue: model.value,
      'onUpdate:modelValue': (value: unknown) => {
        model.value = value
      }
    })
  )
  app.mount(host)
  const input = host.querySelector('input')!
  const options = () => [...document.querySelectorAll<HTMLElement>('[role="option"]')]
  async function open() {
    host.querySelector<HTMLButtonElement>('[aria-label="展开选项"]')!.click()
    await vi.waitFor(() => expect(options().length).toBeGreaterThan(0))
  }
  async function type(text: string) {
    input.value = text
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
  }
  return { model, input, open, options, type, unmount: () => app.unmount() }
}

let view: ReturnType<typeof mountSelect>
afterEach(() => {
  view?.unmount()
  document.body.replaceChildren()
})

describe('选择器的选中值与回写', () => {
  it('区分 null 选项、布尔值和未选择', async () => {
    view = mountSelect(
      [
        { title: '全部', value: null },
        { title: '否', value: false }
      ],
      null
    )
    expect(view.input.value).toBe('全部')
    await view.open()
    view.options()[1]!.click()
    await nextTick()
    expect(view.model.value).toBe(false)
    expect(view.input.value).toBe('否')
    await view.open()
    view.options()[0]!.click()
    expect(view.model.value).toBeNull()
    view.model.value = undefined
    await nextTick()
    expect(view.input.value).toBe('')
  })

  it.each([true, false])('对象副本能回显，多选取消时只保留自定义值，returnObject=%s', async returnObject => {
    const option = { title: '版本一', value: { version: 1 } }
    const selected = returnObject ? option : option.value
    view = mountSelect([option], [structuredClone(selected), '其他'], { returnObject, multiple: true })
    expect(document.body.textContent).toContain('版本一')
    await view.open()
    view.options()[0]!.click()
    await nextTick()
    expect(view.model.value).toEqual(['其他'])
    view.options()[0]!.click()
    expect(view.model.value).toEqual(['其他', selected])
  })

  it('按位置移除重复值，清空多选返回空数组', async () => {
    view = mountSelect(['甲'], ['甲', '乙', '甲'], { multiple: true, closableChips: true, clearable: true })
    document.querySelector<HTMLButtonElement>('[aria-label="移除 甲"]')!.click()
    await nextTick()
    expect(view.model.value).toEqual(['乙', '甲'])
    document.querySelector<HTMLButtonElement>('[aria-label="清空选择"]')!.click()
    expect(view.model.value).toEqual([])
  })

  it('单选返回原始对象，清空返回 null', async () => {
    const option = { title: '版本', value: 'v1' }
    view = mountSelect([option], null, { returnObject: true, clearable: true })
    await view.open()
    view.options()[0]!.click()
    await nextTick()
    expect(view.model.value).toBe(option)
    expect(view.input.value).toBe('版本')
    document.querySelector<HTMLButtonElement>('[aria-label="清空选择"]')!.click()
    expect(view.model.value).toBeNull()
  })

  it('创建时忽略首尾空格，并按标题、选项值和已选自定义值判重', async () => {
    view = mountSelect([{ title: '模型', value: 'model' }], ['已有'], {
      searchable: true,
      creatable: true,
      multiple: true
    })
    await view.open()
    for (const text of [' 模型 ', 'model', '已有']) {
      await view.type(text)
      expect(document.body.textContent).not.toContain('添加「')
    }
    await view.type(' 新增 ')
    const create = view.options().find(item => item.textContent?.includes('添加「新增」'))
    expect(create).toBeDefined()
    create!.click()
    expect(view.model.value).toEqual(['已有', '新增'])
  })
})
