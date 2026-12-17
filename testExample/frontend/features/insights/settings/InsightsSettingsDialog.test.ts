// @vitest-environment jsdom
import { createApp, h, nextTick, reactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import InsightsSettingsDialog from '@/features/insights/settings/InsightsSettingsDialog.vue'
import { insightsSettings } from '@/features/insights/settings/service'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError } from '@/shared/services/http'
import type { InsightsSettings, InsightsStatus } from '@/types/insights'

const toastSpy = vi.fn()
vi.mock('@/shared/composables/useToast', () => ({
  useToast: () => ({ showToast: toastSpy })
}))

vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: {
    props: ['modelValue', 'confirm', 'busy'],
    emits: ['update:modelValue', 'confirm'],
    template:
      '<div v-if="modelValue"><slot /><button data-save :disabled="confirm?.disabled" @click="$emit(\'confirm\')">保存</button></div>'
  }
}))

vi.mock('@/shared/components/overlay/ConfirmDialog.vue', () => ({
  default: {
    props: ['modelValue'],
    emits: ['confirm', 'update:modelValue'],
    template: '<div v-if="modelValue"><button data-confirm-paid @click="$emit(\'confirm\')">确认启用</button></div>'
  }
}))

vi.mock('@/shared/components/overlay/DraftGuard.vue', () => ({
  default: { template: '<div />' }
}))

vi.mock('@/shared/ui/button/Button.vue', () => ({
  default: {
    props: ['disabled'],
    emits: ['click'],
    template: '<button type="button" :disabled="disabled" @click="$emit(\'click\')"><slot /></button>'
  }
}))

vi.mock('@/shared/ui/field/Input.vue', () => ({
  default: { props: ['modelValue'], template: '<input />' }
}))

vi.mock('@/shared/ui/select/Select.vue', () => ({
  default: { props: ['modelValue'], template: '<select />' }
}))

const baseSettings = (autoEnabled: boolean): InsightsSettings => ({
  fallbackProtocol: 'messages',
  review: { autoEnabled, model: '' },
  groupChat: { enabled: false, timedSpeech: false, intervalMinutes: 30, dailyCallLimit: 20 }
})

const baseStatus: InsightsStatus = {
  sessions: 3,
  userTurns: 12,
  today: { chatCalls: 0, backgroundCalls: 0 },
  runningReviewTask: '',
  runningChatRound: '',
  runningBackgrounds: 0,
  extraction: {
    requestLogsEnabled: true,
    running: false,
    lastRunAt: 0,
    lastSuccessAt: 0,
    lastError: ''
  }
}

const cleanups: Array<() => void> = []

beforeEach(() => {
  setActivePinia(createPinia())
  toastSpy.mockReset()
})

afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
})

describe('InsightsSettingsDialog 提交后状态同步', () => {
  it.each([true, false])('保存结果需核对时阻止重复提交，并按生效配置更新基线（已提交 %s）', async committed => {
    const getSpy = vi
      .spyOn(insightsSettings, 'get')
      .mockResolvedValueOnce(baseSettings(false))
      .mockResolvedValueOnce(baseSettings(true))
    vi.spyOn(insightsSettings, 'status').mockResolvedValue(baseStatus)
    vi.spyOn(insightsSettings, 'save').mockRejectedValueOnce(
      committed
        ? new ApiError('保存对话复盘设置失败（已写入，请刷新查看实际状态）', 500, undefined, 'CONFIG_COMMITTED', true)
        : new TypeError('network down')
    )

    const pinia = createPinia()
    setActivePinia(pinia)
    const auth = useAuthStore()
    auth.setApiKey('test-key')
    auth.confirmAuthentication(auth.generation)

    const onChanged = vi.fn()
    const state = reactive({ open: true })
    const root = document.createElement('div')
    document.body.append(root)
    const app = createApp({
      render: () =>
        h(InsightsSettingsDialog, {
          modelValue: state.open,
          scope: 'materials',
          'onUpdate:modelValue': (v: boolean) => {
            state.open = v
          },
          onChanged
        })
    })
    app.use(pinia)
    app.mount(root)
    cleanups.push(() => {
      app.unmount()
      root.remove()
    })

    await vi.waitFor(() => expect(root.querySelector('input[type="checkbox"]')).not.toBeNull())

    // 勾选自动复盘 -> 点击保存 -> 确认付费开启弹窗
    const reviewCheckbox = root.querySelector<HTMLInputElement>('input[type="checkbox"]')!
    reviewCheckbox.checked = true
    reviewCheckbox.dispatchEvent(new Event('change'))
    await nextTick()

    root.querySelector<HTMLButtonElement>('[data-save]')!.click()
    await vi.waitFor(() => expect(root.querySelector('[data-confirm-paid]')).not.toBeNull())
    root.querySelector<HTMLButtonElement>('[data-confirm-paid]')!.click()

    if (!committed) {
      await vi.waitFor(() => expect(root.textContent).toContain('无法确认保存结果'))
      expect(root.querySelector<HTMLButtonElement>('[data-save]')!.disabled).toBe(true)
      const reload = Array.from(root.querySelectorAll('button')).find(button =>
        button.textContent?.includes('重新读取设置')
      )
      reload!.click()
    }
    await vi.waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    expect(getSpy).toHaveBeenCalledTimes(2)
    expect(insightsSettings.save).toHaveBeenCalledTimes(1)
    if (committed) expect(root.textContent).toContain('已写入')
    expect(root.querySelector<HTMLButtonElement>('[data-save]')!.disabled).toBe(true)
  })
})
