import { describe, expect, it, vi } from 'vitest'
import { createSSRApp, nextTick } from 'vue'
import { renderToString } from '@vue/server-renderer'
import { useChannelModal } from '@/features/channels/composables/useChannelModal'
import { channelEditorOptions } from '@/features/channels/composables/useChannelModalOptions'
import { CHANNEL_PRESETS, resolveChannelPreset } from '@/features/channels/utils/channelPresets'
import type { ApiTab } from '@/features/channels/services/channel-api'

vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ apiKey: null, clearAuth: vi.fn() }) }))

async function setup(entry: ApiTab, extra: Partial<Parameters<typeof useChannelModal>[0]> = {}) {
  let editor!: ReturnType<typeof useChannelModal>
  const emit = vi.fn()
  await renderToString(
    createSSRApp({
      setup() {
        editor = useChannelModal({ show: false, channelType: entry, initialPoolId: 'target-pool', ...extra }, emit)
        return () => null
      }
    })
  )
  return { editor, emit }
}
const preset = (id: string) => {
  const found = CHANNEL_PRESETS.find(item => item.id === id)
  if (!found) throw new Error(`缺少预设 ${id}`)
  return found
}

describe('官方渠道快捷接入', () => {
  it('Responses 入口可选择 Gemini 上游协议', () => {
    const services = channelEditorOptions('responses').services.map(option => option.value)
    expect(services).toEqual(['responses', 'openai', 'claude', 'gemini'])
  })

  it('详细草稿返回快速提交时保留编辑，并共用字段规范化', async () => {
    const { editor, emit } = await setup('responses')
    const input = '名称：初始名称\nURL：https://api.example.com/v1\n密钥：sk-fixture-0123456789abcdefghij'
    editor.parseQuickInput(input)
    editor.toggleMode()
    await nextTick()
    Object.assign(editor.form, {
      name: '  详细名称  ',
      maxConcurrency: 8,
      maxBranchConcurrency: 4,
      serviceType: 'claude',
      modelMapping: { ' alias ': [' model ', 'model'] },
      description: '  保留说明  ',
      reasoningEffort: 'high',
      proxyMode: 'custom',
      proxyUrl: 'http://localhost:7897'
    })
    editor.toggleMode()
    expect(editor.quickInput.value).toBe(input)
    expect(editor.quickServiceType.value).toBe('claude')
    editor.handleQuickSubmit()
    expect(emit).toHaveBeenCalledWith(
      'save',
      expect.objectContaining({
        name: '详细名称',
        maxConcurrency: 8,
        maxBranchConcurrency: 4,
        serviceType: 'claude',
        modelMapping: { alias: ['model'] },
        description: '保留说明',
        reasoningEffort: 'high',
        proxyMode: 'custom',
        proxyUrl: 'http://localhost:7897'
      }),
      { isQuickAdd: true }
    )
    // 父级保存失败后草稿与原文仍可重试，提交不会重置编辑会话。
    editor.handleQuickSubmit()
    expect(emit.mock.calls.filter(call => call[0] === 'save')).toHaveLength(2)
    expect(editor.quickInput.value).toBe(input)
    expect(editor.form.modelMapping).toEqual({ ' alias ': [' model ', 'model'] })
  })

  it('从详细模式返回后预览与提交均使用最新地址、名称和密钥数量', async () => {
    const { editor, emit } = await setup('responses')
    editor.parseQuickInput('https://original.example.com\nsk-fixture-0123456789abcdefghij')
    editor.toggleMode()
    await nextTick()
    editor.baseUrlsText.value = 'https://edited.example.com'
    editor.form.baseUrl = editor.baseUrlsText.value
    editor.form.baseUrls = []
    editor.form.name = '新名称'
    editor.form.apiKeys = ['sk-fixture-1', 'sk-fixture-2']
    editor.toggleMode()
    expect(editor.quickPreview.value).toEqual({
      urls: ['https://edited.example.com'],
      keyCount: 2,
      name: '新名称'
    })
    editor.handleQuickSubmit()
    expect(emit).toHaveBeenCalledWith(
      'save',
      expect.objectContaining({
        baseUrl: 'https://edited.example.com',
        apiKeys: ['sk-fixture-1', 'sk-fixture-2'],
        name: '新名称'
      }),
      { isQuickAdd: true }
    )
  })

  it('快速提交沿用详细参数校验，失败时保留草稿', async () => {
    const { editor, emit } = await setup('responses')
    editor.parseQuickInput('https://api.example.com/v1\nsk-fixture-0123456789abcdefghij')
    editor.form.maxBranchConcurrency = 0
    editor.handleQuickSubmit()
    expect(emit).not.toHaveBeenCalled()
    expect(editor.submitError.value).toContain('分支并发')
    expect(editor.quickInput.value).toContain('api.example.com')
  })

  it.each([
    ['messages', 'claude', 'https://api.deepseek.com/anthropic/v1/messages'],
    ['responses', 'responses', 'https://api.deepseek.com/responses'],
    ['chat', 'openai', 'https://api.deepseek.com/chat/completions']
  ] as const)('DeepSeek 在 %s 入口保存对应的原生端点', async (entry, serviceType, url) => {
    const { editor, emit } = await setup(entry)
    editor.form.poolId = 'target-pool'
    editor.quickInput.value = 'sk-existing-fixture'
    editor.parseQuickInput()
    editor.applyProviderPreset(preset('deepseek'))
    await nextTick()
    editor.handleQuickSubmit()
    expect(emit).toHaveBeenCalledWith(
      'save',
      expect.objectContaining({
        serviceType,
        baseUrl: url,
        useFullUrl: true,
        apiKeys: ['sk-existing-fixture'],
        poolId: 'target-pool'
      }),
      { isQuickAdd: true }
    )
  })

  it.each([
    ['responses', 'anthropic', 'claude', 'claude-code', 'Claude Code'],
    ['messages', 'openai', 'responses', 'codex', 'Codex']
  ] as const)('%s 入口选 %s 时使用目标协议和目标身份', async (entry, vendor, upstream, mode, identity) => {
    const { editor, emit } = await setup(entry)
    editor.quickInput.value = 'sk-existing-fixture'
    editor.parseQuickInput()
    editor.applyProviderPreset(preset(vendor))
    editor.form.clientIdentityMode = mode
    expect(editor.quickServiceType.value).toBe(upstream)
    // 身份选项与上游协议解耦：固定六项，显式身份可跨协议选择。
    expect(editor.clientIdentityModeItems.value.map(item => item.value)).toEqual([
      'inherit',
      'api',
      'claude-code',
      'codex',
      'antigravity',
      'opencode'
    ])
    expect(editor.clientIdentityModeItems.value.find(item => item.value === mode)?.title).toContain(identity)
    editor.handleQuickSubmit()
    expect(emit).toHaveBeenCalledWith(
      'save',
      expect.objectContaining({
        serviceType: upstream,
        clientIdentityMode: mode
      }),
      { isQuickAdd: true }
    )
    editor.toggleMode()
    await nextTick()
    expect(editor.form.serviceType).toBe(upstream)
    expect(editor.supportsClientIdentity.value).toBe(true)
  })

  it('详细模式选择渠道商及模式往返保留已有密钥、分组和映射', async () => {
    const { editor } = await setup('responses')
    editor.isQuickMode.value = false
    Object.assign(editor.form, {
      name: '自定义名称',
      apiKeys: ['sk-edited-key'],
      poolId: 'existing-pool',
      modelMapping: { alias: ['actual-model'] }
    })
    editor.applyProviderPreset(preset('anthropic'))
    await nextTick()
    editor.toggleMode()
    editor.applyProviderPreset(preset('deepseek'))
    editor.toggleMode()
    await nextTick()
    expect(editor.form).toMatchObject({
      name: '自定义名称',
      apiKeys: ['sk-edited-key'],
      poolId: 'existing-pool',
      modelMapping: { alias: ['actual-model'] },
      serviceType: 'responses'
    })
  })

  it('Gemini 动态模型路径不使用固定完整 URL，继续输入 Key 后保留协议', async () => {
    const { editor, emit } = await setup('messages')
    // Messages 入口优先按厂商首选 Gemini 协议转换。
    editor.applyProviderPreset(preset('google'))
    editor.quickInput.value += '\nsk-existing-fixture'
    editor.parseQuickInput()
    editor.handleQuickSubmit()
    expect(emit).toHaveBeenCalledWith('save', expect.objectContaining({ serviceType: 'gemini', useFullUrl: false }), {
      isQuickAdd: true
    })
  })

  it('Gemini 入口快速添加默认支持原生图片理解', async () => {
    const { editor, emit } = await setup('gemini')
    editor.applyProviderPreset(preset('google'))
    editor.quickInput.value += '\nsk-gemini-fixture-1234567890'
    editor.parseQuickInput()
    editor.handleQuickSubmit()
    expect(emit).toHaveBeenCalledWith(
      'save',
      expect.objectContaining({
        serviceType: 'gemini',
        visionCapable: true,
        visionLayerEnabled: false
      }),
      { isQuickAdd: true }
    )
  })

  it('粘贴整段中文配置时按本次输入解析名称、地址和密钥', async () => {
    const { editor } = await setup('messages')
    editor.parseQuickInput('名称：商汤\nURL：https://token.sensenova.cn/v1\n密钥：sk-fixture-0123456789abcdefghij')
    expect(editor.quickInput.value).toContain('token.sensenova.cn')
    expect(editor.detectedBaseUrls.value).toEqual(['https://token.sensenova.cn/v1'])
    expect(editor.detectedApiKeys.value).toEqual(['sk-fixture-0123456789abcdefghij'])
    expect(editor.detectedChannelName.value).toBe('商汤')
  })

  it('从公用图片理解池入口打开时默认进入快速模式并带上池子身份', async () => {
    const vision = await setup('messages', { show: true, draftPreset: 'vision' })
    expect(vision.editor.isQuickMode.value).toBe(true)
    expect(vision.editor.form.visionCapable).toBe(true)
    expect(vision.editor.form.excludeFromConversation).toBe(true)
    vision.editor.parseQuickInput(
      '名称：视觉渠道\nURL：https://vision.example.com/v1\n密钥：sk-vision-fixture-1234567890'
    )
    vision.editor.handleQuickSubmit()
    expect(vision.emit).toHaveBeenCalledWith(
      'save',
      expect.objectContaining({
        name: '视觉渠道',
        visionCapable: true,
        excludeFromConversation: true
      }),
      { isQuickAdd: false }
    )
  })

  it('不声明不存在的转换，也不把对话接口用于 Embeddings/Images', () => {
    expect(resolveChannelPreset(preset('anthropic'), 'chat')).toBeUndefined()
    expect(resolveChannelPreset(preset('deepseek'), 'embeddings')).toBeUndefined()
    expect(resolveChannelPreset(preset('openai'), 'images')).toBeUndefined()
    expect(resolveChannelPreset(preset('openai'), 'chat')?.protocol).toBe('chat')
    expect(resolveChannelPreset(preset('deepseek'), 'gemini')?.protocol).toBe('chat')
  })
})
