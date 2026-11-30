// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import * as channels from '@/features/channels'
import { createTranslationCatalog, createTranslationState } from '@/features/extensions/skills/composables/translationCatalog'
import type { Channel, ModelAvailabilityRow } from '@/types'

afterEach(() => { vi.restoreAllMocks() })

it('按协议区分同 ID 渠道，同一模型保留排名最高的观测', async () => {
  const catalog = createTranslationCatalog()
  const channel: Channel = { id: 'shared', index: 0, name: '翻译', serviceType: 'openai', baseUrl: '', apiKeys: [] }
  catalog.translationChannels.value = [
    { protocol: 'messages', key: 'messages', channel: { ...channel, defaultModel: 'default' } },
    { protocol: 'responses', key: 'responses', channel }
  ]
  expect(catalog.defaultChannelKey.value).toBe('messages')

  const counts = { success: 3, failure: 0, unsupported: 0, credential: 0, rateLimited: 0, ignored: 0 }
  const recent: ModelAvailabilityRow = {
    ...counts, recent: counts, channelId: 'shared', channelName: '翻译', model: 'observed',
    state: 'healthy', lastSeen: 1, candidates: [], buckets: []
  }
  const historical = { ...recent, recent: { ...counts, success: 0 } }
  vi.spyOn(channels, 'getModelAvailability').mockImplementation(async protocol => ({
    rows: protocol === 'responses' ? [historical, recent] : [], generatedAt: 1, minSamples: 1
  }))

  await catalog.loadTranslationAvailability()
  expect(catalog.defaultChannelKey.value).toBe('responses')
  const state = createTranslationState()
  await catalog.loadTranslationModels(catalog.defaultChannelKey.value, state)
  expect(state.model).toBe('observed')
  expect(state.modelOptions).toEqual([{ title: 'observed · 近 1 小时 100.0%（3 次）', value: 'observed' }])

  const other = createTranslationState()
  await catalog.loadTranslationModels('messages', other)
  expect(other.modelOptions).toEqual([{ title: 'default', value: 'default' }])
})
