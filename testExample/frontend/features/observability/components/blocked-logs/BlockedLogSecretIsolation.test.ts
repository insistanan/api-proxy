// @vitest-environment jsdom
import { createApp, h, nextTick, reactive, type VNode } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BlockedLogDetailDialog from '@/features/observability/components/blocked-logs/BlockedLogDetailDialog.vue'
import BlockedLogSecretList from '@/features/observability/components/blocked-logs/BlockedLogSecretList.vue'
import { observabilityApi } from '@/api/observability'
import { settingsApi } from '@/api/settings'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError } from '@/shared/services/http'
import type { AppSettings, BlockedLogEntry, BlockedLogSecret } from '@/types'

const toastSpy = vi.fn()
const copySpy = vi.fn()

vi.mock('@/shared/composables/useToast', () => ({
  useToast: () => ({ showToast: toastSpy })
}))

vi.mock('@/shared/composables/useClipboard', () => ({
  useClipboard: () => ({ copyText: copySpy })
}))

vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: {
    props: ['modelValue', 'title'],
    emits: ['update:modelValue'],
    template: '<div v-if="modelValue" data-dialog><slot /><div data-actions><slot name="actions" /></div></div>'
  }
}))

vi.mock('@/shared/components/overlay/ConfirmDialog.vue', () => ({
  default: {
    props: ['modelValue', 'title', 'message', 'confirmText', 'loading'],
    emits: ['update:modelValue', 'confirm'],
    template:
      '<div v-if="modelValue" data-confirm><span>{{ message }}</span><slot name="secondary" /><button data-confirm-ok @click="$emit(\'confirm\')">{{ confirmText }}</button></div>'
  }
}))

vi.mock('@/shared/components/data/JsonPreviewTrigger.vue', () => ({
  default: { template: '<div><slot /></div>' }
}))

vi.mock('@/shared/ui/button/Button.vue', () => ({
  default: {
    props: ['disabled', 'loading'],
    emits: ['click'],
    template:
      '<button type="button" :disabled="disabled" :data-loading="loading ? \'true\' : \'false\'" @click="$emit(\'click\')"><slot /></button>'
  }
}))

vi.mock('@/shared/ui/feedback/Badge.vue', () => ({
  default: { template: '<span><slot /></span>' }
}))

vi.mock('@/shared/ui/feedback/Progress.vue', () => ({
  default: { template: '<div data-progress />' }
}))

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const cleanups: Array<() => void> = []

function mountLogView(render: () => VNode) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const root = document.createElement('div')
  document.body.append(root)
  const app = createApp({ render })
  app.use(pinia)
  app.mount(root)
  cleanups.push(() => {
    app.unmount()
    root.remove()
  })
  return root
}

beforeEach(() => {
  toastSpy.mockReset()
  copySpy.mockReset()
})

afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
})

function makeEntry(id: number): BlockedLogEntry {
  return {
    id,
    canReveal: true,
    hitCount: 1,
    timestamp: '2026-08-10T10:00:00Z',
    createdAt: '2026-08-10T10:00:00Z',
    apiType: 'messages',
    blockType: 'credential',
    ruleName: 'api_key',
    promptSnippet: 'mode=block source=user path=messages[0].content\n[凭据已隐藏:api_key]'
  }
}

describe('拦截记录原文读取与加入放行异步隔离', () => {
  it('切换记录、关闭重开同记录或认证变化时忽略旧的原文读取成功与失败', async () => {
    const first = deferred<{ secrets: BlockedLogSecret[] }>()
    const second = deferred<{ secrets: BlockedLogSecret[] }>()
    const third = deferred<{ secrets: BlockedLogSecret[] }>()
    const signals: Array<AbortSignal | undefined> = []

    const spy = vi.spyOn(observabilityApi, 'revealBlockedLogSecrets').mockImplementation((_id, signal) => {
      signals.push(signal)
      if (signals.length === 1) return first.promise
      if (signals.length === 2) return second.promise
      return third.promise
    })

    const state = reactive({
      modelValue: true,
      selectedLog: makeEntry(1) as BlockedLogEntry | null,
      loading: false
    })
    const root = mountLogView(() =>
      h(BlockedLogDetailDialog, {
        modelValue: state.modelValue,
        'onUpdate:modelValue': (val: boolean) => {
          state.modelValue = val
        },
        selectedLog: state.selectedLog,
        loading: state.loading
      })
    )

    const clickReveal = () => {
      const btn = Array.from(root.querySelectorAll('button')).find(el => el.textContent?.includes('查看'))
      expect(btn).toBeTruthy()
      btn!.click()
    }

    // 1. 打开记录 1 发起读取，随后切到记录 2；旧读取迟到失败不得污染记录 2。
    clickReveal()
    await nextTick()
    expect(spy).toHaveBeenCalledTimes(1)

    state.selectedLog = makeEntry(2)
    await nextTick()
    expect(signals[0]?.aborted).toBe(true)

    first.reject(new Error('old read failed'))
    await Promise.resolve()
    await nextTick()
    expect(root.textContent).not.toContain('old read failed')

    // 2. 在记录 2 发起读取，关闭再重开记录 2，发起新读取；旧成功结果不得覆盖新弹窗。
    clickReveal()
    await nextTick()
    state.modelValue = false
    await nextTick()
    expect(signals[1]?.aborted).toBe(true)

    state.modelValue = true
    await nextTick()
    clickReveal()
    await nextTick()

    second.resolve({
      secrets: [{ placeholder: 'AUDIT_OLD', found: true, original: 'stale-secret', kind: 'audit' }]
    })
    await Promise.resolve()
    await nextTick()
    expect(root.textContent).not.toContain('stale-secret')

    // 3. 认证代次变化立即取消在途读取并清空展示。
    const auth = useAuthStore()
    auth.clearAuth()
    await nextTick()
    expect(signals[2]?.aborted).toBe(true)
    third.resolve({
      secrets: [{ placeholder: 'AUDIT_NEW', found: true, original: 'new-secret', kind: 'audit' }]
    })
    await Promise.resolve()
    await nextTick()
    expect(root.textContent).not.toContain('new-secret')
  })

  it('BlockedLogSecretList 免疫原型键并隔离切列表后的迟到写入', async () => {
    const pending = deferred<unknown>()
    const allowlistResult = (added: boolean) => ({
      added,
      alreadyExists: !added,
      reenabledAllowlist: false,
      reenabledEntryCount: 0,
      contentSafetyDisabled: false,
      allowlistEnabled: true,
      mode: 'exact',
      entryCount: 1,
      patternCount: 0
    })
    vi.spyOn(observabilityApi, 'addBlockedLogAllowlist')
      .mockImplementationOnce(() => pending.promise as never)
      .mockRejectedValueOnce(new ApiError('配置已提交但收尾失败', 500, undefined, undefined, true))

    const state = reactive<{ items: BlockedLogSecret[] }>({
      items: [{ placeholder: 'AUDIT_PROTO', found: true, original: 'constructor', kind: 'audit' }]
    })
    const root = mountLogView(() => h(BlockedLogSecretList, { items: state.items }))

    // 原文为 "constructor" 时不应误判为已放行。
    const allowBtn = () =>
      Array.from(root.querySelectorAll('button')).find(
        el => el.textContent?.includes('加入放行') || el.textContent?.includes('已放行')
      )
    expect(allowBtn()?.textContent?.trim()).toBe('加入放行')

    // 发起写入后切换列表；旧写入晚到不得把新列表标记为已放行。
    allowBtn()!.click()
    await nextTick()
    state.items = [{ placeholder: 'AUDIT_NEXT', found: true, original: 'next-value', kind: 'audit' }]
    await nextTick()

    pending.resolve(allowlistResult(true))
    await Promise.resolve()
    await nextTick()
    expect(allowBtn()?.textContent?.trim()).toBe('加入放行')

    // 已提交但未确认生效时不能再点击提交。
    vi.spyOn(settingsApi, 'getSettings').mockRejectedValueOnce(new Error('network down'))
    allowBtn()!.click()
    await vi.waitFor(() => expect(root.textContent).toContain('已提交，待核对'))
    await vi.waitFor(() =>
      expect(toastSpy).toHaveBeenCalledWith(expect.stringContaining('重新读取放行列表失败'), 'warning')
    )
    expect(toastSpy).toHaveBeenCalledTimes(1)
  })

  it('放行已提交时回读实际开关，保留收尾警告且只提交一次', async () => {
    const write = vi
      .spyOn(observabilityApi, 'addBlockedLogAllowlist')
      .mockRejectedValueOnce(new ApiError('已提交但收尾失败', 500, undefined, 'CONFIG_COMMITTED', true))
    vi.spyOn(settingsApi, 'getSettings').mockResolvedValueOnce({
      contentSafety: { enabled: false, allowlist: { enabled: true, entries: ['sample'] } }
    } as AppSettings)
    const items: BlockedLogSecret[] = [{ placeholder: 'AUDIT_ONE', found: true, original: 'sample', kind: 'audit' }]
    const root = mountLogView(() => h(BlockedLogSecretList, { items }))
    Array.from(root.querySelectorAll('button'))
      .find(button => button.textContent?.includes('加入放行'))!
      .click()
    await vi.waitFor(() => expect(root.textContent).toContain('已保存'))
    expect(toastSpy).toHaveBeenCalledWith(expect.stringContaining('规则尚未启用'), 'warning')
    expect(write).toHaveBeenCalledTimes(1)
  })

  it.each([true, false])('列表关闭时可选择是否启用已有规则（启用 %s）', async enable => {
    const conflict = new ApiError(
      '放行列表当前关闭，继续将同时启用旧条目',
      409,
      {
        reenabledEntryCount: 3,
        contentSafetyRevision: 'rev-3'
      },
      'ALLOWLIST_ENABLE_CONFIRM'
    )
    const addSpy = vi
      .spyOn(observabilityApi, 'addBlockedLogAllowlist')
      .mockRejectedValueOnce(conflict)
      .mockResolvedValueOnce({
        added: true,
        alreadyExists: false,
        reenabledAllowlist: enable,
        reenabledEntryCount: enable ? 3 : 0,
        contentSafetyDisabled: false,
        allowlistEnabled: enable,
        mode: 'exact',
        entryCount: 4,
        patternCount: 0
      } as never)

    const state = reactive<{ items: BlockedLogSecret[] }>({
      items: [{ placeholder: 'AUDIT_ONE', found: true, original: 'sk-demo-1234567890', kind: 'audit' }]
    })
    const root = mountLogView(() => h(BlockedLogSecretList, { items: state.items }))

    const allowBtn = () =>
      Array.from(root.querySelectorAll('button')).find(
        el => el.textContent?.includes('加入放行') || el.textContent?.includes('已放行')
      )
    allowBtn()!.click()
    await vi.waitFor(() => expect(root.querySelector('[data-confirm]')).toBeTruthy())
    expect(root.querySelector('[data-confirm]')?.textContent).toContain('3')
    // 未确认前不再次提交，也未标记为已放行。
    expect(addSpy).toHaveBeenCalledTimes(1)
    expect(allowBtn()?.textContent?.trim()).toBe('加入放行')
    const action = enable ? '[data-confirm-ok]' : '[data-confirm] button:not([data-confirm-ok])'
    root.querySelector<HTMLButtonElement>(action)!.click()
    await vi.waitFor(() => expect(root.textContent).toContain(enable ? '已放行' : '已保存'))
    expect(addSpy).toHaveBeenLastCalledWith(
      expect.objectContaining({
        mode: 'exact',
        confirmEnable: enable,
        saveOnly: !enable,
        expectedContentSafetyRevision: 'rev-3'
      })
    )
  })
})
