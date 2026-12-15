// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive, type SetupContext } from 'vue'
import ChannelPicker from '@/shared/components/domain/ChannelPicker.vue'
import type { ChannelSelectionOption } from '@/types/channel-selection'

// 用可操作控件保留组件的联动与 v-model 行为，避免测试第三方弹层实现。
vi.mock('@/shared/ui/select/Select.vue', () => ({
  default: {
    props: ['modelValue', 'items', 'label', 'disabled', 'itemTitle', 'itemValue', 'errorMessages'],
    emits: ['update:modelValue'],
    setup:
      (
        props: {
          modelValue: string
          label: string
          disabled: boolean
          items: Array<string | Record<string, string>>
          itemValue?: string
          itemTitle?: string
          errorMessages?: string
        },
        { emit, slots }: SetupContext
      ) =>
      () =>
        h('label', [
          props.label,
          h(
            'select',
            {
              'aria-label': props.label,
              value: props.modelValue,
              disabled: props.disabled,
              onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLSelectElement).value)
            },
            [
              h('option', { value: '' }, '自动'),
              ...(props.items as Array<string | Record<string, string>>).map(item =>
                typeof item === 'string'
                  ? h('option', { value: item }, item)
                  : h(
                      'option',
                      { value: item[props.itemValue || 'value'] },
                      slots.item?.({ item }) ?? item[props.itemTitle || 'title']
                    )
              )
            ]
          ),
          props.errorMessages
        ])
  }
}))
vi.mock('@/shared/ui/check/Checkbox.vue', () => ({
  default: {
    props: ['modelValue', 'label', 'disabled'],
    emits: ['update:modelValue'],
    setup:
      (props: { modelValue: boolean; label: string; disabled: boolean }, { emit }: SetupContext) =>
      () =>
        h('input', {
          type: 'checkbox',
          'aria-label': props.label,
          checked: props.modelValue,
          disabled: props.disabled,
          onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).checked)
        })
  }
}))
const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
})
const options: ChannelSelectionOption[] = [
  {
    id: 'a',
    name: 'A',
    kind: 'messages',
    poolId: 'one',
    poolName: '分组一',
    defaultModel: 'model-a',
    models: ['model-a']
  },
  { id: 'b', name: 'B', kind: 'messages', poolId: 'two', models: ['model-b'] },
  { id: 'c', name: 'C', kind: 'chat', poolId: 'default', models: ['model-c'] }
]
function mount(scope = true, initial = {}) {
  const state = reactive({
    protocol: '',
    pool: '',
    channel: '',
    model: '',
    valid: false,
    options: [...options],
    ...initial
  })
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({
    render: () =>
      h(ChannelPicker, {
        options: state.options,
        allowScope: scope,
        allowAuto: true,
        showModel: true,
        modelValue: state.channel,
        selectedProtocol: state.protocol,
        selectedPool: state.pool,
        selectedModel: state.model,
        'onUpdate:modelValue': value => {
          state.channel = value
        },
        'onUpdate:selectedProtocol': value => {
          state.protocol = value
        },
        'onUpdate:selectedPool': value => {
          state.pool = value
        },
        'onUpdate:selectedModel': value => {
          state.model = value
        },
        onValid: value => {
          state.valid = value
        }
      })
  })
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    host.remove()
  })
  const choose = async (label: string, value: string) => {
    if (label === '协议') {
      const title = { messages: 'Messages', responses: 'Responses', chat: 'Chat', gemini: 'Gemini' }[value]
      ;[...host.querySelectorAll<HTMLButtonElement>('[aria-label="协议"] button')]
        .find(button => button.textContent === title)!
        .click()
      await nextTick()
      return
    }
    const select = host.querySelector<HTMLSelectElement>(`select[aria-label="${label}"]`)!
    select.value =
      [...select.options].find(option => option.value === value || option.textContent?.startsWith(value))?.value ??
      value
    select.dispatchEvent(new Event('change'))
    await nextTick()
  }
  const auto = async (value: boolean) => {
    const checkbox = host.querySelector<HTMLInputElement>('input')!
    checkbox.checked = value
    checkbox.dispatchEvent(new Event('change'))
    await nextTick()
  }
  return { state, host, choose, auto }
}
describe('ChannelPicker 成员路由范围', () => {
  it('同名模型按协议和渠道分别选择，并保存完整路由范围', async () => {
    const sources: ChannelSelectionOption[] = [
      {
        id: 'a',
        name: '消息渠道',
        kind: 'messages',
        poolId: 'one',
        poolName: '分组一',
        models: ['shared-model', 'shared-model']
      },
      { id: 'b', name: '聊天渠道', kind: 'chat', models: ['shared-model'] },
      { id: 'c', name: '停用渠道', kind: 'responses', status: 'disabled', models: ['shared-model'] }
    ]
    const { host, choose, state } = mount(true, { options: sources })
    await nextTick()
    const items = [...host.querySelector<HTMLSelectElement>('select[aria-label="模型"]')!.options].filter(item =>
      item.textContent?.includes('shared-model')
    )
    expect(items).toHaveLength(2)
    const chat = items.find(item => item.textContent?.includes('聊天渠道'))!
    await choose('模型', chat.value)
    expect(state).toMatchObject({ model: 'shared-model', protocol: 'chat', pool: 'default', channel: 'b', valid: true })
    expect(host.querySelector<HTMLInputElement>('input')?.checked).toBe(false)
  })
  it('模型来源随协议、分组和固定渠道缩小范围', async () => {
    const sources: ChannelSelectionOption[] = [
      { id: 'a', name: '渠道 A', kind: 'messages', poolId: 'one', poolName: '分组一', models: ['shared-model'] },
      {
        id: 'b',
        name: '渠道 B',
        kind: 'messages',
        poolId: 'two',
        poolName: '分组二',
        models: ['shared-model', 'other-model']
      },
      { id: 'c', name: '渠道 C', kind: 'messages', poolId: 'one', poolName: '分组一', models: ['shared-model'] },
      { id: 'd', name: '渠道 D', kind: 'chat', models: ['shared-model'] }
    ]
    const { host, choose, auto } = mount(true, { options: sources })
    const modelText = () => host.querySelector('select[aria-label="模型"]')!.textContent
    await auto(false)
    await choose('协议', 'messages')
    expect(modelText()).toContain('Messages · 分组二 · 渠道 B')
    expect(modelText()).not.toContain('渠道 D')
    await choose('分组', 'one')
    expect(modelText()).toContain('Messages · 分组一 · 渠道 A')
    expect(modelText()).toContain('Messages · 分组一 · 渠道 C')
    expect(modelText()).not.toContain('渠道 B')
    expect(modelText()).not.toContain('other-model')
    await choose('渠道', 'a')
    expect(modelText()).toContain('Messages · 分组一 · 渠道 A')
    expect(modelText()).not.toContain('渠道 C')
  })
  it('只选协议或分组即可保存，模型可以独立指定', async () => {
    const { state, choose, auto, host } = mount()
    await nextTick()
    await choose('模型', 'model-c')
    expect(state.model).toBe('model-c')
    expect(state.valid).toBe(true)
    await auto(true)
    await auto(false)
    expect(state.valid).toBe(false)
    await choose('协议', 'messages')
    expect(state).toMatchObject({ protocol: 'messages', pool: '', channel: '', valid: true })
    expect(host.querySelector('select[aria-label="渠道"]')).toBeNull()
    await choose('分组', 'one')
    expect(state).toMatchObject({ pool: 'one', channel: '', valid: true })
    expect(host.querySelector('select[aria-label="渠道"]')?.textContent).not.toContain('B')
    await choose('渠道', 'a')
    expect(state.model).toBe('model-a')
    await choose('渠道', '')
    expect(state).toMatchObject({ protocol: 'messages', pool: 'one', channel: '', valid: true })
    await auto(true)
    expect(state).toMatchObject({ protocol: '', pool: '', channel: '', valid: true })
  })
  it('保存的分组或渠道失效时提示错误，不默默修改草稿', async () => {
    const { state, host } = mount(true, { protocol: 'messages', pool: 'one', channel: 'a', model: 'custom' })
    await nextTick()
    state.options = options.map(option => (option.id === 'a' ? { ...option, poolId: 'two' } : option))
    await nextTick()
    expect(state.valid).toBe(false)
    expect(state.pool).toBe('one')
    expect(state.model).toBe('custom')
    expect(host.textContent).toContain('已选渠道当前不可用')
  })
  it('暂停、备选、禁用渠道不产生协议、分组或模型候选', async () => {
    const hidden = ['suspended', 'deprecated', 'disabled'].map(status => ({
      id: status,
      name: status,
      kind: 'responses',
      poolId: status,
      status,
      models: [`${status}-model`]
    }))
    const { host, choose, auto, state } = mount(true, { options: [...options, ...hidden] })
    await auto(false)
    expect(host.querySelector('[aria-label="协议"]')?.textContent).not.toContain('Responses')
    await choose('协议', 'messages')
    await choose('分组', 'one')
    expect(host.querySelector('select[aria-label="渠道"]')?.textContent).toContain('A')
    expect(host.querySelector('select[aria-label="渠道"]')?.textContent).not.toContain('B')
    await choose('渠道', 'a')
    state.options = state.options.map(item => (item.id === 'a' ? { ...item, status: 'disabled' } : item))
    await nextTick()
    expect(state.valid).toBe(false)
    expect(host.textContent).toContain('已选渠道当前不可用')
  })
  it('原有消费者仍须选择具体渠道，清空渠道恢复自动模式', async () => {
    const { state, choose, auto, host } = mount(false)
    await auto(false)
    await choose('协议', 'messages')
    await choose('分组', 'one')
    expect(state.valid).toBe(false)
    await choose('渠道', 'a')
    expect(state.valid).toBe(true)
    await choose('渠道', '')
    expect(host.querySelector<HTMLInputElement>('input')?.checked).toBe(true)
  })
})
