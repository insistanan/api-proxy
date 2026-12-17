import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { observabilityApi } from '@/api/observability'
import {
  apiTypeColor,
  apiTypeLabel,
  contentSafetyApiTypes,
  dispositionLabel,
  parseBlockedLogSnippet,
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
  it('按实际动作区分脱敏原文与拦截原文，旧记录保留中性标签', () => {
    expect(revealSecretActionLabel('masked')).toBe('查看脱敏原文')
    expect(revealSecretFieldLabel('masked')).toBe('脱敏原文')
    expect(revealSecretActionLabel('blocked')).toBe('查看拦截原文')
    expect(revealSecretFieldLabel('blocked')).toBe('拦截原文')
    expect(revealSecretActionLabel('audited')).toBe('查看命中原文')
    expect(revealSecretFieldLabel(undefined)).toBe('命中原文')
    expect(ruleLabel('bank_card')).toBe('银行卡号')
    expect(ruleLabel('known_sensitive_immutable')).toBe('不可改写片段命中已知敏感值')
  })

  it('配置模式不能代替实际结果，历史记录仅展示已知事实', () => {
    const entry = {
      id: 1,
      apiType: 'chat',
      blockType: 'credential',
      timestamp: '',
      createdAt: '',
      hitCount: 1,
      canReveal: true,
      promptSnippet: 'mode=mask source=tool_argument path=args.user name\n隐藏'
    } as const
    expect(dispositionLabel(entry)).toBe('脱敏模式（实际动作未记录）')
    expect(dispositionLabel({ ...entry, stage: 'request', actualAction: 'masked' })).toBe('请求 · 已脱敏')
    expect(dispositionLabel({ ...entry, stage: 'response', actualAction: 'audited' })).toBe('响应 · 仅记录，未改写')
    expect(dispositionLabel({ ...entry, stage: 'request', actualAction: 'unmodified' })).toBe('请求 · 未完成脱敏')
    expect(parseBlockedLogSnippet(entry.promptSnippet).path).toBe('args.user name')
    expect(parseBlockedLogSnippet('mode=restore_miss source=session_mapping\n未还原').source).toBe('会话映射')
    expect(parseBlockedLogSnippet('mode=allowlist source=user\n已放行').content).toBe('已放行')
    expect(parseBlockedLogSnippet('mode=unknown\n历史记录').content).toBe('mode=unknown\n历史记录')
  })

  it('支持 Images 入口展示与筛选选项', () => {
    expect(contentSafetyApiTypes).toContain('images')
    expect(apiTypeLabel('images')).toBe('Images')
    expect(apiTypeColor('images')).toBe('warning')
  })

  it('通过 POST /api/blocked-logs/allowlist 提交放行条目与匹配模式', async () => {
    const payload = {
      added: true,
      alreadyExists: false,
      reenabledAllowlist: false,
      reenabledEntryCount: 0,
      contentSafetyDisabled: false,
      allowlistEnabled: true,
      mode: 'exact',
      entryCount: 1,
      patternCount: 0
    }
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(payload), { status: 200 }))
    vi.stubGlobal('fetch', fetch)

    const result = await observabilityApi.addBlockedLogAllowlist({ entry: 'sk-demo-*', mode: 'exact' })
    expect(result).toEqual(payload)
    expect(fetch.mock.calls[0][0]).toBe('/api/blocked-logs/allowlist')
    expect(fetch.mock.calls[0][1].method).toBe('POST')
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ entry: 'sk-demo-*', mode: 'exact' })
  })

  it('放行列表的精确值与通配模式使用独立标签', () => {
    expect(ruleLabel('allowlist_exact')).toBe('放行列表·精确值')
    expect(ruleLabel('allowlist_wildcard')).toBe('放行列表·通配模式')
  })
})
