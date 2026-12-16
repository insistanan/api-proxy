import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { observabilityApi } from '@/api/observability'
import {
  revealSecretActionLabel,
  revealSecretFieldLabel,
  ruleLabel
} from '@/features/observability/utils/blockedLogPresentation'

vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ apiKey: null, clearAuth: vi.fn() }) }))

beforeEach(() => {
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('内容安全拦截展示与放行接口', () => {
  it('按处置模式区分脱敏原文与拦截原文文案', () => {
    expect(revealSecretActionLabel('mask')).toBe('查看脱敏原文')
    expect(revealSecretFieldLabel('mask')).toBe('脱敏原文')
    expect(revealSecretActionLabel('block')).toBe('查看拦截原文')
    expect(revealSecretFieldLabel('block')).toBe('拦截原文')
    expect(revealSecretActionLabel('audit')).toBe('查看命中原文')
    expect(revealSecretFieldLabel('audit')).toBe('命中原文')
    expect(ruleLabel('bank_card')).toBe('银行卡号')
    expect(ruleLabel('known_sensitive_immutable')).toBe('不可改写片段命中已知敏感值')
  })

  it('通过 POST /api/blocked-logs/allowlist 提交放行条目', async () => {
    const fetch = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ added: true, entry: 'sk-demo-*' }), { status: 200 })
    )
    vi.stubGlobal('fetch', fetch)

    const result = await observabilityApi.addBlockedLogAllowlist('sk-demo-*')
    expect(result).toEqual({ added: true, entry: 'sk-demo-*' })
    expect(fetch.mock.calls[0][0]).toBe('/api/blocked-logs/allowlist')
    expect(fetch.mock.calls[0][1].method).toBe('POST')
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ entry: 'sk-demo-*' })
  })
})
