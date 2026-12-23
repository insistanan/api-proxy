// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { computed, effectScope, ref } from 'vue'
import { useDisguiseSettings } from '@/features/settings/composables/useDisguiseSettings'
import { useModelSuggestions } from '@/features/settings/composables/useModelSuggestions'
import type { SettingsSection } from '@/features/settings/composables/types'
import type { ClientDisguiseStatus } from '@/types'
import { searchApi } from '@/api/search'
import { settingsApi } from '@/api/settings'
import { useConfigTransfer } from '@/features/settings/composables/useConfigTransfer'
import { useScheduleSettings } from '@/features/settings/composables/useScheduleSettings'
import { useSearchSettings } from '@/features/settings/composables/useSearchSettings'
import type { ConfirmRequest } from '@/shared/composables/useConfirm'
import { ApiError } from '@/shared/services/http'
import type { ConfigImportResult, ScheduleConfig } from '@/types/settings'
import type { SearchConfig } from '@/types/search'

afterEach(() => {
  vi.restoreAllMocks()
})

it('切换身份时取消旧读取，结果未知时不允许重复提交，重读失败不能宣称成功', async () => {
  const scope = effectScope()
  const saving = ref(false)
  const reload = ref(false)
  const section = ref<SettingsSection>('gateway')
  const editor = scope.run(() => useDisguiseSettings(saving, reload, section))!
  const get = vi.spyOn(settingsApi, 'getClientDisguise').mockResolvedValue({
    identitiesByProtocol: { messages: 'off', chat: 'off', gemini: 'antigravity', responses: 'codex' }
  } as ClientDisguiseStatus)
  const save = vi.spyOn(settingsApi, 'setClientDisguise').mockRejectedValueOnce(new TypeError('网络不可用'))
  try {
    expect(await editor.loadDisguiseStatus()).toBe(true)
    const old = editor.loadDisguiseStatus()
    const pending = editor.setClientDisguiseIdentity('messages', 'claude-code')
    expect(saving.value).toBe(true)
    expect(get.mock.calls[1][0].aborted).toBe(true)
    expect(await old).toBe(false)
    await pending
    expect(reload.value).toBe(true)
    expect(saving.value).toBe(false)
    await editor.setClientDisguiseIdentity('messages', 'claude-code')
    expect(save).toHaveBeenCalledOnce()
    get.mockRejectedValueOnce(new Error('暂时不可用'))
    expect(await editor.loadDisguiseStatus()).toBe(false)
    expect(editor.disguiseInfo.value).toBeNull()
    expect(editor.disguiseStatusError.value).toBe('暂时不可用')
  } finally {
    scope.stop()
  }
})

it('模型建议写入结果未知后只能重新读取，失败保留当前草稿', async () => {
  const reload = ref(false)
  const editor = useModelSuggestions(ref(false), reload)
  const get = vi.spyOn(settingsApi, 'getModelSuggestions').mockResolvedValue([])
  const save = vi.spyOn(settingsApi, 'saveModelSuggestions').mockRejectedValueOnce(new TypeError('网络不可用'))
  expect(await editor.load()).toBe(true)
  editor.newNames.value = 'example'
  editor.addModels()
  await editor.save()
  expect(reload.value).toBe(true)
  await editor.save()
  expect(save).toHaveBeenCalledOnce()
  get.mockRejectedValueOnce(new Error('读取失败'))
  expect(await editor.load(true)).toBe(false)
  expect(editor.entries.value[0].name).toBe('example')
  expect(await editor.load(true)).toBe(true)
  expect(editor.dirty.value).toBe(false)
})

function search(revision: string, maxResults: number): SearchConfig {
  return {
    revision,
    maxResults,
    defaultReadId: '',
    defaultSearchId: '',
    maxChars: 10000,
    timeoutSeconds: 30,
    channels: []
  }
}

it('强制重读取代旧的搜索设置请求，失败不清空原草稿', async () => {
  const editor = useSearchSettings(ref(false), ref(false))
  const get = vi
    .spyOn(searchApi, 'getConfig')
    .mockResolvedValueOnce(search('old', 4))
    .mockResolvedValueOnce(search('new', 7))
  const old = editor.load()
  const fresh = editor.load(true)
  expect(await old).toBe(false)
  expect(get.mock.calls[0][0]?.aborted).toBe(true)
  expect(await fresh).toBe(true)
  expect(editor.draft.value?.maxResults).toBe(7)
  editor.draft.value!.maxResults = 11
  get.mockRejectedValueOnce(new Error('未能读取'))
  expect(await editor.load()).toBe(false)
  expect(await editor.load(true)).toBe(false)
  expect(editor.draft.value?.maxResults).toBe(11)
  expect(editor.dirty.value).toBe(true)
  get.mockResolvedValueOnce(search('imported', 9))
  expect(await editor.load(true)).toBe(true)
  expect(editor.draft.value?.maxResults).toBe(9)
  expect(editor.dirty.value).toBe(false)
})

it.each([
  new ApiError('搜索设置已变化', 409),
  new ApiError('收尾失败', 500, undefined, 'CONFIG_COMMITTED', true),
  new ApiError('未收到完整配置', 200, undefined, 'INVALID_RESPONSE'),
  new TypeError('连接中断')
])('搜索设置保存后需要重读时保留草稿并阻止重发：%s', async error => {
  const reload = ref(false)
  const editor = useSearchSettings(ref(false), reload)
  vi.spyOn(searchApi, 'getConfig').mockResolvedValueOnce(search('before', 4)).mockResolvedValueOnce(search('after', 8))
  const save = vi.spyOn(searchApi, 'saveConfig').mockRejectedValueOnce(error)
  expect(await editor.load()).toBe(true)
  editor.draft.value!.maxResults = 6
  await editor.save()
  expect(reload.value).toBe(true)
  expect(editor.dirty.value).toBe(true)
  expect(editor.draft.value?.maxResults).toBe(6)
  await editor.save()
  expect(save).toHaveBeenCalledOnce()
  expect(await editor.load(true)).toBe(true)
  expect(editor.draft.value?.maxResults).toBe(8)
  expect(editor.dirty.value).toBe(false)
})

function schedule(): ScheduleConfig {
  return {
    fingerprint: { enabled: false, protocols: [], topN: 3, intervalMinutes: 120 },
    chatEnabled: false,
    chatTimedSpeech: false,
    chatIntervalMinutes: 15,
    reviewAutoEnabled: false,
    cacheKeepalives: [],
    extractionMinutes: 2,
    insightsPollSeconds: 60,
    reviewIdleMinutes: 180,
    chatActiveMinutes: 10,
    chatJitterPercent: 0,
    chatActiveWindowMinutes: 120,
    chatActiveRounds: 6,
    chatAwaySpeech: false,
    disguiseSyncMinutes: 360,
    skillsRepairMinutes: 5,
    skillsCollectMinutes: 180,
    channelLifecycleMinutes: 60,
    deprecatedCleanupHours: 12,
    conversationCleanupMinutes: 10,
    sessionCleanupMinutes: 5,
    safetyHistoryCleanupMinutes: 1,
    sensitiveMappingCleanupHours: 24,
    metricsCleanupHours: 1,
    logCleanupMinutes: 1,
    fingerprintCleanupHours: 1,
    performanceScoreSeconds: 30,
    forestSyncSeconds: 2
  }
}

async function scheduleEditor() {
  const reload = ref(false)
  const editor = useScheduleSettings(ref(false), reload)
  vi.spyOn(settingsApi, 'getSchedules').mockResolvedValue(schedule())
  const status = vi.spyOn(settingsApi, 'getFingerprintScheduleStatus').mockResolvedValue({
    running: false,
    checked: 0,
    lastRunAt: 0,
    nextRunAt: 0,
    lastError: ''
  })
  expect(await editor.load()).toBe(true)
  editor.value.value!.chatIntervalMinutes = 29
  return { editor, reload, status }
}

it('定时任务保存后只刷新检测状态，状态失败不撤销已保存的基线', async () => {
  const { editor, status, reload } = await scheduleEditor()
  const old = editor.refreshStatus()
  status.mockRejectedValueOnce(new Error('状态不可用'))
  vi.spyOn(settingsApi, 'updateSchedules').mockResolvedValue({ ...schedule(), chatIntervalMinutes: 29 })
  await editor.save()
  await old
  expect(status.mock.calls[1][0]?.aborted).toBe(true)
  expect(editor.notice.value?.message).toContain('已保存')
  expect(editor.error.value).toBe('状态不可用')
  expect(editor.dirty.value).toBe(false)
  expect(reload.value).toBe(false)
})

it.each(['空响应', '随机浮动', '离线发言', '保活开关'])('成功响应缺少%s时保留草稿且不允许重复保存', async field => {
  const { editor, reload } = await scheduleEditor()
  const incomplete =
    field === '空响应'
      ? {}
      : field === '随机浮动'
        ? { ...schedule(), chatJitterPercent: undefined }
        : field === '离线发言'
          ? { ...schedule(), chatAwaySpeech: undefined }
          : { ...schedule(), cacheKeepalives: [{ protocol: 'chat', channelId: 'sample', paused: false }] }
  const save = vi.spyOn(settingsApi, 'updateSchedules').mockResolvedValue(incomplete as ScheduleConfig)
  await editor.save()
  expect(reload.value).toBe(true)
  expect(editor.value.value?.chatIntervalMinutes).toBe(29)
  expect(editor.dirty.value).toBe(true)
  await editor.save()
  expect(save).toHaveBeenCalledOnce()
})

it.each(['rejected', 'committed', 'offline', 'invalid', 'incomplete', 'refresh'])(
  '导入结果为 %s 时按是否明确拒绝决定是否允许重试',
  async result => {
    const reload = ref(false)
    const confirm = vi.fn<(request: ConfirmRequest) => void>()
    const apply = vi.fn().mockResolvedValue({ refreshed: false })
    const editor = useConfigTransfer(
      ref(false),
      reload,
      computed(() => ['联网搜索']),
      confirm,
      apply
    )
    const send = vi.spyOn(settingsApi, 'importConfig')
    if (result === 'rejected') send.mockRejectedValueOnce(new ApiError('配置无效', 400))
    if (result === 'committed')
      send.mockRejectedValueOnce(new ApiError('部分导入', 500, undefined, 'CONFIG_COMMITTED', true))
    if (result === 'offline') send.mockRejectedValueOnce(new TypeError('网络不可用'))
    if (result === 'invalid') send.mockRejectedValueOnce(new ApiError('无效响应', 200, undefined, 'INVALID_RESPONSE'))
    if (result === 'incomplete') send.mockResolvedValueOnce({} as ConfigImportResult)
    if (result === 'refresh')
      send.mockResolvedValueOnce({
        settings: {},
        importedFiles: ['config.json'],
        contentSafetyRevision: 'r'
      } as ConfigImportResult)
    const input = document.createElement('input')
    Object.defineProperty(input, 'files', { value: [new File(['{}'], 'config.json')] })
    editor.fileInput.value = input
    editor.handleFileSelected()
    const request = confirm.mock.calls[0][0]
    expect(request.message).toContain('联网搜索')
    await request.action()
    expect(reload.value).toBe(result !== 'rejected')
    expect(editor.importing.value).toBe(false)
    expect(apply).toHaveBeenCalledTimes(result === 'refresh' ? 1 : 0)
    if (reload.value) {
      await request.action()
      expect(send).toHaveBeenCalledOnce()
    }
  }
)
