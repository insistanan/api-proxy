// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, onMounted, type SetupContext } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import MemberDialog from '@/features/insights/groupchat/components/MemberDialog.vue'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { useAuthStore } from '@/shared/stores/auth'
import type { ChatMember, MemberRouting } from '@/types/insights'

vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: {
    setup:
      (_: unknown, { slots }: SetupContext) =>
      () =>
        h('div', [slots.default?.(), slots.actions?.()])
  }
}))
vi.mock('@/shared/components/overlay/DraftGuard.vue', () => ({ default: { render: () => null } }))
vi.mock('@/shared/components/overlay/ConfirmDialog.vue', () => ({ default: { render: () => null } }))
vi.mock('@/features/insights/groupchat/components/MemberAvatar.vue', () => ({ default: { render: () => null } }))
vi.mock('@/features/insights/groupchat/components/MemberRoutingFields.vue', () => ({
  default: {
    props: ['modelValue'],
    emits: ['update:modelValue', 'valid'],
    setup(props: { modelValue: MemberRouting }, { emit }: SetupContext) {
      onMounted(() => emit('valid', true))
      return () =>
        h(
          'button',
          {
            'data-route': JSON.stringify(props.modelValue),
            onClick: () =>
              emit('update:modelValue', {
                protocol: 'responses',
                poolId: 'selected-pool',
                channelId: '',
                model: 'custom-model'
              })
          },
          '设置成员路由'
        )
    }
  }
}))
const cleanups: Array<() => void> = []
beforeEach(() => {
  setActivePinia(createPinia())
})
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
})
function mount() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setApiKey('fixture')
  auth.confirmAuthentication(auth.generation)
  const member: ChatMember = {
    key: 'gpt',
    family: 'gpt',
    displayName: 'GPT',
    nickname: '龙王',
    topModel: 'history-model',
    persona: '人设',
    personaLocked: false,
    personaSummaryCount: 3,
    personaUpdatedAt: 0,
    avatarMediaId: '',
    joinedAt: 0,
    lastSpokeAt: 0,
    offlineReason: '',
    summaryCount: 3,
    latestSummaryAt: 0,
    routing: { protocol: 'chat', poolId: 'saved-pool', channelId: 'saved-channel', model: 'saved-model' }
  }
  const host = document.createElement('div')
  document.body.append(host)
  const changed = vi.fn()
  const close = vi.fn()
  const app = createApp(MemberDialog, { member, enabled: true, onChanged: changed, onClose: close })
  app.use(pinia)
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    host.remove()
  })
  const click = async (text: string) => {
    ;[...host.querySelectorAll('button')].find(button => button.textContent?.includes(text))!.click()
    await nextTick()
  }
  return { host, auth, changed, close, click, member }
}
describe('成员资料路由草稿', () => {
  it('回显独立路由，编辑不污染成员，保存提交完整覆盖', async () => {
    const edit = vi.spyOn(groupchat, 'edit').mockResolvedValue()
    const { host, member, click } = mount()
    await nextTick()
    expect(host.querySelector('[data-route]')?.getAttribute('data-route')).toContain('saved-channel')
    await click('设置成员路由')
    expect(member.routing.channelId).toBe('saved-channel')
    await click('保存成员资料')
    await nextTick()
    expect(edit).toHaveBeenCalledWith(
      'gpt',
      expect.objectContaining({
        routing: { protocol: 'responses', poolId: 'selected-pool', channelId: '', model: 'custom-model' }
      }),
      expect.any(AbortSignal)
    )
    const save = [...host.querySelectorAll('button')].find(button => button.textContent?.includes('保存成员资料'))!
    expect(save.disabled).toBe(true)
  })
  it('切换认证取消未完成保存，迟到结果不回写', async () => {
    let finish!: () => void
    const edit = vi.spyOn(groupchat, 'edit').mockImplementation(
      () =>
        new Promise<void>(resolve => {
          finish = resolve
        })
    )
    const { auth, click, changed, close } = mount()
    await nextTick()
    await click('设置成员路由')
    await click('保存成员资料')
    const signal = edit.mock.calls[0]![2]!
    auth.setApiKey('new-session')
    await nextTick()
    expect(signal.aborted).toBe(true)
    finish()
    await nextTick()
    await nextTick()
    expect(changed).not.toHaveBeenCalled()
    expect(close).toHaveBeenCalled()
  })
})
