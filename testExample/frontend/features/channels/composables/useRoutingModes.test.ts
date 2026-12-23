import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { computed, effectScope, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { settingsApi } from '@/api/settings'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError } from '@/shared/services/http'
import { useRoutingModes } from '@/features/channels/composables/useRoutingModes'
import type { ApiTab } from '@/types'

const flags = {
  messages: false,
  responses: true,
  chat: true,
  gemini: true,
  images: false,
  embeddings: true,
  decisions: true
}
const identities = { chat: 'off', messages: 'off', responses: 'codex', gemini: 'antigravity' }
const status = { identitiesByProtocol: identities, sync: { syncing: false }, antigravityPrompt: { source: 'builtin' } }

beforeEach(() => {
  setActivePinia(createPinia())
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

it('开关和身份必须由当前服务端确认，不能接受空响应、错协议或缺项', async () => {
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ fuzzyModeByProtocol: { chat: false } }))
    .mockResolvedValueOnce(Response.json({ success: true, protocol: 'messages', circuitBreakerEnabled: false }))
    .mockResolvedValueOnce(Response.json({ ...status, identitiesByProtocol: { ...identities, gemini: 'off' } }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
    .mockResolvedValueOnce(Response.json({ protocol: 'chat', identity: 'off' }))
    .mockResolvedValueOnce(Response.json({ protocol: 'chat', identity: 'codex' }))
  vi.stubGlobal('fetch', fetch)
  const signal = new AbortController().signal
  const invalid = { code: 'INVALID_RESPONSE' }
  await expect(settingsApi.getFuzzyMode(signal)).rejects.toMatchObject(invalid)
  await expect(settingsApi.setCircuitBreaker('chat', false)).rejects.toMatchObject(invalid)
  await expect(settingsApi.getClientDisguise(signal)).rejects.toMatchObject(invalid)
  await expect(settingsApi.setClientDisguise('chat', 'codex')).rejects.toMatchObject(invalid)
  await expect(settingsApi.setClientDisguise('chat', 'codex')).rejects.toMatchObject(invalid)
  await expect(settingsApi.setClientDisguise('chat', 'codex')).resolves.toBeUndefined()
})

it.each(['离开页面', '切换登录'])('%s 后既不应用旧写入，也不为旧请求重新读取或提示', async transition => {
  const scope = effectScope()
  const notify = vi.fn()
  const get = vi.spyOn(settingsApi, 'getFuzzyMode').mockResolvedValue(flags)
  vi.spyOn(settingsApi, 'getCircuitBreaker').mockResolvedValue(flags)
  vi.spyOn(settingsApi, 'getClientDisguise').mockRejectedValue(new Error('不可用'))
  vi.spyOn(settingsApi, 'setFuzzyMode').mockRejectedValue(new TypeError('连接中断'))
  vi.spyOn(settingsApi, 'setCircuitBreaker').mockResolvedValue()
  try {
    const routing = scope.run(() =>
      useRoutingModes(
        computed(() => 'messages' as const),
        notify
      )
    )!
    await routing.loadModes()
    notify.mockClear()
    const writes = [routing.toggleFuzzyMode(), routing.toggleCircuitBreaker()]
    if (transition === '切换登录') useAuthStore().setApiKey(null)
    else scope.stop()
    await Promise.all(writes)
    expect(routing.fuzzyUnknown.value).toBe(true)
    expect(routing.circuitUnknown.value).toBe(true)
    expect(get).toHaveBeenCalledOnce()
    expect(notify).not.toHaveBeenCalled()
  } finally {
    scope.stop()
  }
})

it('已提交的故障转移开关只重读生效值，不提示写入失败', async () => {
  const scope = effectScope()
  const notify = vi.fn()
  const get = vi
    .spyOn(settingsApi, 'getFuzzyMode')
    .mockResolvedValueOnce(flags)
    .mockResolvedValueOnce({ ...flags, messages: true })
  vi.spyOn(settingsApi, 'getCircuitBreaker').mockResolvedValue(flags)
  vi.spyOn(settingsApi, 'getClientDisguise').mockRejectedValue(new Error('不可用'))
  const put = vi
    .spyOn(settingsApi, 'setFuzzyMode')
    .mockRejectedValue(new ApiError('同步失败', 500, undefined, 'CONFIG_COMMITTED', true))
  try {
    const routing = scope.run(() =>
      useRoutingModes(
        computed(() => 'messages' as const),
        notify
      )
    )!
    await routing.loadModes()
    notify.mockClear()
    await routing.toggleFuzzyMode()
    expect(routing.fuzzyEnabled.value).toBe(true)
    expect(get).toHaveBeenCalledTimes(2)
    expect(put).toHaveBeenCalledOnce()
    expect(notify).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('已写入'), 'warning')
  } finally {
    scope.stop()
  }
})

it('入口切换不改变正在写入的协议，结果不明时只回读，回读失败禁止重发', async () => {
  const scope = effectScope()
  const tab = ref<ApiTab>('messages')
  const notify = vi.fn()
  const fetch = vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === 'PUT') {
      if (url.endsWith('client-disguise')) throw new TypeError('连接中断')
      return Response.json({ protocol: 'messages', success: true, fuzzyModeEnabled: true })
    }
    if (url.endsWith('fuzzy-mode')) return Response.json({ fuzzyModeByProtocol: flags })
    if (url.endsWith('circuit-breaker')) return Response.json({ circuitBreakerByProtocol: flags })
    return Response.json(status)
  })
  vi.stubGlobal('fetch', fetch)
  try {
    const routing = scope.run(() =>
      useRoutingModes(
        computed(() => tab.value),
        notify
      )
    )!
    expect(routing.disguiseUnknown.value).toBe(true)
    await routing.toggleFuzzyMode()
    expect(fetch).not.toHaveBeenCalled()
    await routing.loadModes()
    const write = routing.toggleFuzzyMode()
    tab.value = 'images'
    await write
    expect(routing.fuzzyEnabled.value).toBe(false)
    tab.value = 'messages'
    expect(routing.fuzzyEnabled.value).toBe(true)
    tab.value = 'gemini'
    await routing.setClientDisguiseIdentity('off')
    expect(fetch).toHaveBeenCalledTimes(4)
    tab.value = 'chat'
    fetch.mockRejectedValueOnce(new TypeError('连接中断')).mockResolvedValueOnce(Response.json({}))
    await routing.setClientDisguiseIdentity('codex')
    expect(routing.disguiseUnknown.value).toBe(true)
    expect(fetch.mock.calls[5][1].method).toBeUndefined()
    await routing.setClientDisguiseIdentity('codex')
    expect(fetch).toHaveBeenCalledTimes(6)
    await routing.loadModes()
    expect(routing.disguiseUnknown.value).toBe(false)
    expect(routing.disguiseEnabled.value).toBe(false)
  } finally {
    scope.stop()
  }
})
