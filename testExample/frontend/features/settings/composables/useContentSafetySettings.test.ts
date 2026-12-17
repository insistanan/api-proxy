import { ref } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { settingsApi } from '@/api/settings'
import { useContentSafetySettings } from '@/features/settings/composables/useContentSafetySettings'
import { defaultContentSafety } from '@/features/settings/utils/contentSafetyForm'
import { ApiError } from '@/shared/services/http'
import type { AppSettings, ContentSafetySettings } from '@/types'

function makeSettingsResponse(contentSafety: ContentSafetySettings, contentSafetyRevision: string): AppSettings {
  return {
    contentSafety,
    contentSafetyRevision,
    network: { upstreamProxyUrl: '', upstreamProxyEnabled: false },
    ai: { enabled: false, protocol: 'messages', channelId: '', model: '', retryOnFailure: false },
    disguise: {
      claudeCodeVersion: '',
      codexVersion: '',
      antigravityVersion: '',
      opencodeVersion: '',
      autoUpdateFromRegistry: true,
      identityPatterns: []
    },
    gateway: {
      enableRequestLogs: true,
      enableResponseLogs: false,
      logCaptureMode: 'metadata',
      logBodyLimitKB: 512,
      logRetentionDays: 7,
      logBudgetMB: 256,
      requestTimeout: 60000,
      responseHeaderTimeout: 60,
      streamIdleTimeout: 120,
      streamContentIdleTimeout: 60,
      maxRequestBodySizeMB: 32,
      metricsRetentionDays: 30,
      historyCacheMB: 64,
      enableCORS: false,
      corsOrigin: '*'
    },
    prompts: { entries: [], activeVersion: '' }
  }
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('useContentSafetySettings 并发冲突与基线同步', () => {
  it('保存时携带 expectedContentSafetyRevision，冲突时保留草稿并展示服务端新增放行规则', async () => {
    const initial = defaultContentSafety()
    const serverLatest = defaultContentSafety()
    serverLatest.allowlist.enabled = true
    serverLatest.allowlist.entries = ['sk-log-added']

    const updateSpy = vi
      .spyOn(settingsApi, 'updateSettings')
      .mockRejectedValueOnce(new ApiError('内容安全设置已被其他页面或操作更新', 409, undefined, 'CONFIG_CONFLICT'))
    vi.spyOn(settingsApi, 'getSettings').mockResolvedValueOnce(makeSettingsResponse(serverLatest, 'rev-2'))

    const saving = ref(false)
    const reloadRequired = ref(false)
    const editor = useContentSafetySettings(saving, reloadRequired)
    editor.applySaved(initial, 'rev-1')

    // 用户仅修改总开关
    editor.contentSafety.value.enabled = true
    await editor.saveContentSafetySettings()

    expect(updateSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        expectedContentSafetyRevision: 'rev-1'
      })
    )
    // 冲突时不覆盖用户草稿
    expect(editor.contentSafety.value.enabled).toBe(true)
    expect(editor.dirty.value).toBe(true)
    expect(editor.conflict.value?.changes.some(line => line.includes('sk-log-added'))).toBe(true)
    expect(reloadRequired.value).toBe(false)

    // 用户确认采用服务端最新配置后，更新当前分类基线与指纹
    await editor.adoptServerSettings()
    expect(editor.contentSafety.value.allowlist.entries).toEqual(['sk-log-added'])
    expect(editor.savedRevision.value).toBe('rev-2')
    expect(editor.dirty.value).toBe(false)
    expect(editor.conflict.value).toBeNull()
  })

  it('冲突后拉取服务端最新变化失败时保留草稿并显示刷新失败', async () => {
    vi.spyOn(settingsApi, 'updateSettings').mockRejectedValueOnce(
      new ApiError('内容安全设置已被其他页面或操作更新', 409, undefined, 'CONFIG_CONFLICT')
    )
    vi.spyOn(settingsApi, 'getSettings').mockRejectedValueOnce(new Error('network down'))

    const editor = useContentSafetySettings(ref(false), ref(false))
    editor.applySaved(defaultContentSafety(), 'rev-1')
    editor.contentSafety.value.enabled = true

    await editor.saveContentSafetySettings()

    expect(editor.contentSafety.value.enabled).toBe(true)
    expect(editor.conflict.value?.refreshError).toContain('network down')
  })

  it('重读后缺少版本时保留草稿，不使用上一次的版本或无条件写入', async () => {
    const submit = vi.spyOn(settingsApi, 'updateSettings')
    const editor = useContentSafetySettings(ref(false), ref(false))
    editor.applySaved(defaultContentSafety(), 'rev-1')
    editor.applySaved(defaultContentSafety())
    editor.contentSafety.value.enabled = true
    await editor.saveContentSafetySettings()
    expect(submit).not.toHaveBeenCalled()
    expect(editor.dirty.value).toBe(true)
    expect(editor.notice.value?.message).toContain('重新加载')
  })

  it('保存成功却缺少新版本时，必须重读后才能再次提交', async () => {
    const saved = makeSettingsResponse(defaultContentSafety(), 'rev-2')
    delete saved.contentSafetyRevision
    const submit = vi.spyOn(settingsApi, 'updateSettings').mockResolvedValueOnce(saved)
    const reloadRequired = ref(false)
    const editor = useContentSafetySettings(ref(false), reloadRequired)
    editor.applySaved(defaultContentSafety(), 'rev-1')
    editor.contentSafety.value.enabled = true
    await editor.saveContentSafetySettings()
    await editor.saveContentSafetySettings()
    expect(submit).toHaveBeenCalledTimes(1)
    expect(reloadRequired.value).toBe(true)
    expect(editor.notice.value?.type).toBe('warning')
  })

  it('保存返回缺省 contentSafety 时按已提交收尾异常置 reloadRequired', async () => {
    vi.spyOn(settingsApi, 'updateSettings').mockResolvedValueOnce({} as AppSettings)

    const reloadRequired = ref(false)
    const editor = useContentSafetySettings(ref(false), reloadRequired)
    editor.applySaved(defaultContentSafety(), 'rev-1')
    editor.contentSafety.value.enabled = true

    await editor.saveContentSafetySettings()

    expect(reloadRequired.value).toBe(true)
    expect(editor.notice.value?.type).toBe('warning')
  })
})
