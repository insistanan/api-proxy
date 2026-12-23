// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, type EffectScope } from 'vue'
import { searchApi } from '@/api/search'
import { useSearchChannels } from '@/features/channels/composables/useSearchChannels'
import { useToast } from '@/shared/composables/useToast'
import { ApiError } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { SearchConfig } from '@/types/search'

function config(revision = 'original'): SearchConfig {
  return {
    revision,
    defaultReadId: '',
    defaultSearchId: '',
    maxResults: 5,
    maxChars: 10000,
    timeoutSeconds: 30,
    channels: [
      {
        id: 'sample',
        name: '示例',
        enabled: true,
        url: 'https://example.com',
        provider: 'searxng',
        priority: 1,
        maxConcurrent: 2,
        auth: 'none',
        authName: '',
        key: '',
        instructions: '',
        note: '',
        tags: ['文档'],
        capabilities: ['search'],
        template: ''
      }
    ]
  }
}
const activity = { channels: { sample: { channelId: 'sample', running: 1, queued: 0, limit: 2 } } }
let scope: EffectScope
beforeEach(() => {
  setActivePinia(createPinia())
  scope = effectScope()
  vi.useFakeTimers()
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
})
afterEach(() => {
  scope.stop()
  useToast().clearToasts()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

async function openList() {
  const get = vi.spyOn(searchApi, 'getConfig').mockResolvedValue(config())
  const poll = vi.spyOn(searchApi, 'getActivity').mockResolvedValue(activity)
  const page = scope.run(useSearchChannels)!
  await page.load()
  return { page, get, poll }
}

it('活跃度缺失或格式错误时不能当作没有请求', async () => {
  const fetch = vi.fn()
  vi.stubGlobal('fetch', fetch)
  for (const channels of [
    undefined,
    null,
    [],
    'bad',
    { sample: null },
    { sample: { ...activity.channels.sample, timeWindows: {} } }
  ]) {
    fetch.mockResolvedValueOnce(Response.json({ channels }))
    await expect(searchApi.getActivity()).rejects.toMatchObject({ code: 'INVALID_RESPONSE' })
  }
  fetch.mockResolvedValueOnce(Response.json(activity))
  await expect(searchApi.getActivity()).resolves.toEqual(activity)
})

it.each(['204', '无修订号', '渠道缺字段', '冲突', '连接中断', '已提交'])(
  '%s：保留草稿，重读失败或取消草稿都不能解锁写入',
  async outcome => {
    const { page, get } = await openList()
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    const saved = config('updated')
    if (outcome === '204') fetch.mockResolvedValueOnce(new Response(null, { status: 204 }))
    if (outcome === '无修订号') fetch.mockResolvedValueOnce(Response.json({ ...saved, revision: '' }))
    if (outcome === '渠道缺字段')
      fetch.mockResolvedValueOnce(Response.json({ ...saved, channels: [{ ...saved.channels[0], tags: null }] }))
    if (outcome === '冲突') fetch.mockResolvedValueOnce(Response.json({ error: '配置已变化' }, { status: 409 }))
    if (outcome === '连接中断') fetch.mockRejectedValueOnce(new TypeError('连接中断'))
    if (outcome === '已提交')
      fetch.mockResolvedValueOnce(Response.json({ error: '收尾失败', committed: true }, { status: 500 }))
    const channel = page.config.value!.channels[0]
    page.edit(channel)
    page.draft.value!.tags.push('新增')
    await page.saveDraft()
    expect(channel.tags).toEqual(['文档'])
    expect(page.dirty.value).toBe(true)
    expect(page.reloadRequired.value).toBe(true)
    expect(page.error.value).toContain(outcome === '冲突' ? '别处修改' : outcome === '已提交' ? '已写入' : '结果未确认')
    get.mockRejectedValueOnce(new Error('读取失败')).mockResolvedValueOnce(saved)
    page.requestReload()
    await page.dialog.value.onConfirm()
    expect(page.error.value).toContain('读取失败')
    expect(page.draft.value?.tags).toEqual(['文档', '新增'])
    await page.saveDraft()
    page.cancel()
    await page.dialog.value.onConfirm()
    expect(page.draft.value).toBeUndefined()
    expect(page.dirty.value).toBe(false)
    expect(page.reloadRequired.value).toBe(true)
    await page.replace({ ...channel, enabled: false })
    expect(fetch).toHaveBeenCalledOnce()
    expect(fetch.mock.calls[0][1].method).toBe('PUT')
    await page.requestReload()
    expect(page.reloadRequired.value).toBe(false)
    expect(page.config.value).toEqual(saved)
  }
)

it('明确拒绝可修改后保存，下一次删除使用服务端返回的修订', async () => {
  const { page } = await openList()
  const saved = config('normalized')
  saved.channels[0].name = '生效名称'
  const put = vi
    .spyOn(searchApi, 'saveConfig')
    .mockRejectedValueOnce(new ApiError('名称不合法', 400))
    .mockResolvedValueOnce(saved)
    .mockResolvedValueOnce({ ...saved, revision: 'removed', channels: [] })
  page.edit(page.config.value!.channels[0])
  page.draft.value!.name = '草稿'
  await page.saveDraft()
  expect(page.reloadRequired.value).toBe(false)
  expect(page.draft.value?.name).toBe('草稿')
  page.draft.value!.name = ' 生效名称 '
  await page.saveDraft()
  expect(page.config.value).toEqual(saved)
  expect(page.dirty.value).toBe(false)
  page.remove(saved.channels[0])
  await page.dialog.value.onConfirm()
  expect(put).toHaveBeenLastCalledWith({ ...saved, channels: [] })
  expect(page.config.value?.channels).toEqual([])
})

it.each(['离页', '切换登录'])('%s 后丢弃迟到的读写，不再轮询或发送通知', async transition => {
  const { page, poll } = await openList()
  const channel = page.config.value!.channels[0]
  page.testing.value = channel
  page.refreshAfterTest()
  const signal = poll.mock.calls[poll.mock.calls.length - 1][0]!
  const put = vi.spyOn(searchApi, 'saveConfig')
  if (transition === '离页') put.mockResolvedValueOnce(config('late'))
  else put.mockRejectedValueOnce(new TypeError('连接中断'))
  const pending = page.replace({ ...channel, enabled: false })
  if (transition === '离页') scope.stop()
  else useAuthStore().setApiKey(null)
  await pending
  expect(signal.aborted).toBe(true)
  expect(page.config.value).toBeUndefined()
  expect(page.testing.value).toBeNull()
  expect(page.activityMap.value).toEqual({})
  expect(page.error.value).toBe('')
  expect(useToast().toasts.value).toHaveLength(0)
  await vi.advanceTimersByTimeAsync(12000)
  expect(poll).toHaveBeenCalledTimes(2)
})

it('编辑和隐藏页面时中断轮询及测试后的补读，恢复后失败不抹去上次结果', async () => {
  const { page, poll } = await openList()
  await vi.advanceTimersByTimeAsync(2000)
  expect(poll).toHaveBeenCalledTimes(2)
  page.refreshAfterTest()
  page.edit(page.config.value!.channels[0])
  expect(poll.mock.calls[2][0]?.aborted).toBe(true)
  await vi.advanceTimersByTimeAsync(6000)
  expect(poll).toHaveBeenCalledTimes(3)
  page.cancel()
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  document.dispatchEvent(new Event('visibilitychange'))
  expect(poll.mock.calls[3][0]?.aborted).toBe(true)
  await vi.advanceTimersByTimeAsync(6000)
  expect(poll).toHaveBeenCalledTimes(4)
  poll.mockRejectedValueOnce(new Error('活跃度不可用'))
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  document.dispatchEvent(new Event('visibilitychange'))
  await vi.advanceTimersByTimeAsync(0)
  expect(page.activityError.value).toBe('活跃度不可用')
  expect(page.activityMap.value).toEqual(activity.channels)
  await vi.advanceTimersByTimeAsync(2000)
  expect(page.activityError.value).toBe('')
})
