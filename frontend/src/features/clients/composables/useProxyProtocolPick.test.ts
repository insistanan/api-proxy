import { afterEach, describe, expect, it, vi } from 'vitest'
import { effectScope, ref } from 'vue'
import { fetchHealth, type HealthResponse } from '@/shared/services/health'
import { fetchProxyBaseUrl, useProxyProtocolPick } from '@/features/clients/composables/useProxyProtocolPick'

vi.mock('@/shared/services/health', () => ({ fetchHealth: vi.fn() }))

const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.resetAllMocks()
})

function setupPick() {
  let finish!: (health: HealthResponse) => void
  const pending = new Promise<HealthResponse>(resolve => { finish = resolve })
  vi.mocked(fetchHealth).mockReturnValue(pending)
  const scope = effectScope()
  const providerId = ref('first')
  const apply = vi.fn()
  const state = scope.run(() => useProxyProtocolPick(providerId, apply))!
  cleanups.push(() => scope.stop())
  const complete = async () => {
    const completed = fetchProxyBaseUrl()
    finish({ port: 9996, timestamp: '', uptime: 0, mode: 'test' })
    await completed
  }
  return { providerId, apply, state, scope, complete }
}

describe('连接本代理的提供商归属', () => {
  it('切换提供商后忽略旧连接结果，允许为新提供商重新选择', async () => {
    const { providerId, apply, state, complete } = setupPick()
    state.selectedType.value = 'messages'
    expect(state.loading.value).toBe(true)
    providerId.value = 'second'
    expect(state.selectedType.value).toBeNull()
    expect(state.loading.value).toBe(false)
    await complete()
    expect(apply).not.toHaveBeenCalled()
    state.selectedType.value = 'responses'
    await vi.waitFor(() => expect(apply).toHaveBeenCalledWith('responses', 'http://localhost:9996'))
    expect(state.loading.value).toBe(false)
  })

  it('快速改选协议时只应用最后一次选择，回填时解除等待状态', async () => {
    const { apply, state, complete } = setupPick()
    apply.mockImplementation(() => { expect(state.loading.value).toBe(false) })
    state.selectedType.value = 'messages'
    state.selectedType.value = 'gemini'
    await complete()
    await vi.waitFor(() => expect(apply).toHaveBeenCalledTimes(1))
    expect(apply).toHaveBeenCalledWith('gemini', 'http://localhost:9996')
  })

  it('离开配置页后不回填草稿', async () => {
    const { apply, state, scope, complete } = setupPick()
    state.selectedType.value = 'chat'
    scope.stop()
    await complete()
    expect(apply).not.toHaveBeenCalled()
    expect(state.defaultBaseUrl.value).toBe('')
  })
})
