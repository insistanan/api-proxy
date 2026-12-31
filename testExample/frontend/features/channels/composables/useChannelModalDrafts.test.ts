import { computed, effectScope, reactive, ref, type EffectScope } from 'vue'
import { afterEach, beforeEach, expect, it } from 'vitest'
import type { Channel } from '@/types'
import { useChannelEditor } from '@/features/channels/composables/useChannelEditor'
import { channelEditorOptions } from '@/features/channels/utils/channelEditorOptions'
import { DEFAULT_CLOSED_SECTIONS, type ChannelModalProps } from '@/features/channels/composables/channelModalTypes'
import {
  useChannelModalDrafts,
  type ChannelModalDraftQuickState
} from '@/features/channels/composables/useChannelModalDrafts'

let scope: EffectScope

beforeEach(() => {
  scope = effectScope()
})

afterEach(() => {
  scope.stop()
})

function makeChannel(overrides: Partial<Channel> = {}): Channel {
  return {
    id: 'ch-1',
    index: 0,
    priority: 0,
    name: 'Primary',
    serviceType: 'claude',
    baseUrl: 'https://api.example.com',
    baseUrls: ['https://api.example.com'],
    apiKeys: ['sk-test-1'],
    status: 'active',
    poolId: 'default',
    maxConcurrency: 5,
    maxBranchConcurrency: 3,
    ...overrides
  }
}

it('无视 429 默认关闭，编辑和复制保留设置，关闭时显式提交 false', () => {
  const editor = useChannelEditor('messages')
  expect(editor.form.ignore429).toBe(false)
  const channel = makeChannel({ ignore429: true })
  editor.loadChannelData(channel)
  expect(editor.buildPayload(true).ignore429).toBe(true)
  editor.loadChannelCopy(channel, 'messages')
  expect(editor.buildPayload(false).ignore429).toBe(true)
  editor.form.ignore429 = false
  expect(editor.buildPayload(true).ignore429).toBe(false)
  expect(channel.ignore429).toBe(true)
})

function setupHarness(initialProps: Partial<ChannelModalProps> = {}) {
  return scope.run(() => {
    const props = reactive<ChannelModalProps>({
      show: true,
      channelType: 'messages',
      initialPoolId: 'default',
      allowProtocolChange: true,
      ...initialProps
    })
    const { form, resetForm: resetDraft, loadChannelData, loadChannelCopy } = useChannelEditor(() => props.channelType)
    const detailedSections = reactive({ ...DEFAULT_CLOSED_SECTIONS })
    const baseUrlsText = ref('')
    const newApiKey = ref('')
    const quick: ChannelModalDraftQuickState = {
      isQuickMode: ref(true),
      quickInput: ref(''),
      quickChannelName: ref(''),
      quickPresetEndpoint: ref(undefined),
      quickValuesBeforeReturn: ref(null),
      parseQuickInput: () => {},
      getDefaultServiceTypeValue: () => channelEditorOptions(props.channelType).quickDefault
    }
    const options = {
      serviceTypeOptions: computed(() => channelEditorOptions(props.channelType).services)
    }
    const resetFormFeedback = () => {
      Object.assign(detailedSections, DEFAULT_CLOSED_SECTIONS)
      quick.quickValuesBeforeReturn.value = null
    }
    const resetForm = () => {
      resetDraft()
      form.poolId = props.initialPoolId ?? 'default'
      resetFormFeedback()
      quick.quickPresetEndpoint.value = undefined
      newApiKey.value = ''
      baseUrlsText.value = ''
      quick.quickInput.value = ''
      quick.quickChannelName.value = ''
    }
    const drafts = useChannelModalDrafts({
      props,
      form,
      detailedSections,
      baseUrlsText,
      newApiKey,
      options,
      quick,
      loadChannelData,
      loadChannelCopy,
      resetForm,
      resetFormFeedback
    })
    return { props, form, baseUrlsText, newApiKey, quick, drafts }
  })!
}

it('keeps dirty false after loading existing channel with single-item baseUrls and resets baseline on target switch', () => {
  const { form, baseUrlsText, drafts } = setupHarness()

  drafts.loadExisting(makeChannel({ id: 'ch-1', name: 'One', baseUrls: ['https://one.example.com'] }))
  expect(form.baseUrl).toBe('https://one.example.com')
  expect(form.baseUrls).toEqual([])
  expect(baseUrlsText.value).toBe('https://one.example.com')
  expect(drafts.dirty.value).toBe(false)

  form.name = 'One Edited'
  expect(drafts.dirty.value).toBe(true)

  drafts.loadExisting(makeChannel({ id: 'ch-2', name: 'Two', baseUrl: 'https://two.example.com', baseUrls: [] }))
  expect(form.name).toBe('Two')
  expect(drafts.dirty.value).toBe(false)
})

it('tracks edits across protocol switches and restores clean state when unmodified or reverted', () => {
  const { props, form, newApiKey, drafts } = setupHarness({ allowProtocolChange: true, channelType: 'messages' })

  drafts.openNewOrCopy()
  expect(drafts.dirty.value).toBe(false)

  // 切到 responses 但未修改，再切回 messages 应恢复干净状态
  props.channelType = 'responses'
  drafts.switchProtocol('messages')
  expect(drafts.dirty.value).toBe(true)

  props.channelType = 'messages'
  drafts.switchProtocol('responses')
  expect(drafts.dirty.value).toBe(false)

  // 切到 responses 修改内容后再切回 messages，仍应检测出其他协议的未保存修改
  props.channelType = 'responses'
  drafts.switchProtocol('messages')
  form.name = 'Responses Draft'
  newApiKey.value = 'sk-pending'

  props.channelType = 'messages'
  drafts.switchProtocol('responses')
  expect(drafts.dirty.value).toBe(true)

  // 切回 responses 时草稿（含未提交的 newApiKey）被完整恢复；改回初始值后切回 messages 恢复干净
  props.channelType = 'responses'
  drafts.switchProtocol('messages')
  expect(form.name).toBe('Responses Draft')
  expect(newApiKey.value).toBe('sk-pending')

  form.name = ''
  newApiKey.value = ''
  props.channelType = 'messages'
  drafts.switchProtocol('responses')
  expect(drafts.dirty.value).toBe(false)
})
