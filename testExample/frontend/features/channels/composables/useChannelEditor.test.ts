// 表单提交契约：草稿隔离、地址规范化与协议字段转换。
import { describe, expect, it } from 'vitest'
import {
  buildChannelPayload,
  defaultChannelForm,
  useChannelEditor
} from '@/features/channels/composables/useChannelEditor'
import type { Channel } from '@/types'

const source: Channel = {
  id: 'source-id',
  name: '供应商A',
  index: 3,
  poolId: 'source-pool',
  status: 'disabled',
  serviceType: 'openai',
  baseUrl: 'https://api.example.com/v1',
  baseUrls: ['https://api.example.com/v1', 'https://backup.example.com/v1'],
  apiKeys: ['sk-fixture-key'],
  proxyMode: 'custom',
  proxyUrl: 'http://localhost:8080',
  modelMapping: { '*': ['local-model', 'external-model'], sonnet: ['local-model'] },
  modelMappingChannels: { '*': { 'external-model': 'other-channel' } },
  reasoningEffort: 'high',
  visionLayerEnabled: true,
  visionLayerChannelId: 'vision-channel'
}

describe('渠道编辑器草稿与提交', () => {
  it('只在载入边界归一化旧 Chat 别名，未知上游类型显式拒绝', () => {
    const editor = useChannelEditor('chat')
    editor.loadChannelData({ ...source, serviceType: 'chat' } as unknown as Channel)
    expect(editor.form.serviceType).toBe('openai')
    expect(editor.buildPayload(true).serviceType).toBe('openai')
    expect(() => editor.loadChannelData({ ...source, serviceType: 'unknown' } as unknown as Channel)).toThrow(
      '不支持的上游协议'
    )
  })

  it('名称按密钥绑定，隔离原配置并在提交时清理删除项与空名称', () => {
    const channel = { ...source, apiKeys: ['one', 'two'], apiKeyNames: { one: '主账号', two: '备用' } }
    const editor = useChannelEditor('messages')
    editor.loadChannelData(channel)
    editor.form.apiKeyNames.one = ' 改名 '
    editor.form.apiKeys.reverse()
    expect(editor.buildPayload(true).apiKeyNames).toEqual({ two: '备用', one: '改名' })
    expect(channel.apiKeyNames.one).toBe('主账号')
    editor.form.apiKeys = ['two']
    expect(editor.buildPayload(true).apiKeyNames).toEqual({ two: '备用' })
    editor.form.apiKeyNames.two = ' '
    expect(editor.buildPayload(true).apiKeyNames).toEqual({})
    editor.loadChannelCopy(channel, 'messages')
    expect(editor.form.apiKeyNames).toEqual(channel.apiKeyNames)
    editor.resetForm()
    expect(editor.form.apiKeyNames).toEqual({})
  })

  it('禁用项保留原顺序与内容，草稿隔离并清理已删除条目的禁用状态', () => {
    const channel = { ...source, disabledBaseUrls: [source.baseUrl], disabledApiKeys: ['sk-fixture-key'] }
    const editor = useChannelEditor('messages')
    editor.loadChannelData(channel)
    editor.form.baseUrls.reverse()
    expect(editor.buildPayload(true)).toMatchObject({
      baseUrls: [...source.baseUrls!].reverse(),
      disabledBaseUrls: [source.baseUrl],
      apiKeys: ['sk-fixture-key'],
      disabledApiKeys: ['sk-fixture-key']
    })
    editor.form.disabledBaseUrls.push('https://removed.example.com')
    editor.form.apiKeys = ['sk-replacement']
    expect(editor.buildPayload(true)).toMatchObject({ disabledBaseUrls: [source.baseUrl], disabledApiKeys: [] })
    expect(channel.disabledBaseUrls).toEqual([source.baseUrl])
    expect(channel.disabledApiKeys).toEqual(['sk-fixture-key'])
    editor.resetForm()
    expect(editor.form.disabledBaseUrls).toEqual([])
    expect(editor.form.disabledApiKeys).toEqual([])
  })

  it.each(['messages', 'responses', 'chat', 'gemini'] as const)(
    '%s 保存和载入上游响应方式，旧渠道跟随请求',
    protocol => {
      const editor = useChannelEditor(protocol)
      expect(editor.form.streamMode).toBe('inherit')
      editor.loadChannelData({ ...source, streamMode: 'non_stream' })
      expect(editor.form.streamMode).toBe('non_stream')
      expect(editor.buildPayload(true).streamMode).toBe('non_stream')
      editor.form.streamMode = 'stream'
      expect(editor.buildPayload(true).streamMode).toBe('stream')
      expect(source.streamMode).toBeUndefined()
      editor.loadChannelData(source)
      expect(editor.form.streamMode).toBe('inherit')
      editor.loadChannelCopy({ ...source, streamMode: 'stream' }, protocol as 'messages')
      expect(editor.form.streamMode).toBe('stream')
      editor.resetForm()
      expect(editor.form.streamMode).toBe('inherit')
    }
  )

  it('按转换后的上游保存模式，切换协议不沿用另一家的付费设置', () => {
    const editor = useChannelEditor('messages')
    editor.loadChannelData({ ...source, serviceType: 'responses', gptFastMode: 'off', persistentMode: 'on' })
    expect(editor.buildPayload(true)).toMatchObject({
      gptFastMode: 'off',
      persistentMode: 'on',
      reasoningEffort: 'high'
    })
    expect(editor.buildPayload(true)).not.toHaveProperty('claudeFastMode')
    editor.form.serviceType = 'claude'
    expect(editor.form.claudeFastMode).toBe('inherit')
    editor.form.claudeFastMode = 'on'
    const claude = editor.buildPayload(true)
    expect(claude.claudeFastMode).toBe('on')
    expect(claude).not.toHaveProperty('gptFastMode')
    expect(claude).not.toHaveProperty('persistentMode')
    editor.form.serviceType = 'openai'
    expect(editor.buildPayload(true)).not.toHaveProperty('claudeFastMode')
    const images = useChannelEditor('images')
    images.loadChannelData({ ...source, serviceType: 'responses', gptFastMode: 'on', persistentMode: 'on' })
    expect(images.buildPayload(true)).not.toHaveProperty('gptFastMode')
    expect(images.buildPayload(true)).not.toHaveProperty('persistentMode')
  })

  it.each(['images', 'embeddings', 'decisions'] as const)('%s 不携带对话流式模式', protocol => {
    const editor = useChannelEditor(protocol)
    editor.loadChannelData({ ...source, streamMode: 'stream' })
    expect(editor.form.streamMode).toBe('inherit')
    expect(editor.buildPayload(true)).not.toHaveProperty('streamMode')
  })

  it.each(['responses', 'gemini'] as const)('%s 新渠道默认支持原生图片，编辑保留显式关闭', protocol => {
    expect(defaultChannelForm(protocol).visionCapable).toBe(true)
    const editor = useChannelEditor(protocol)
    editor.loadChannelData({ ...source, visionCapable: false })
    expect(editor.form.visionCapable).toBe(false)
  })

  it('分支并发默认 3，编辑和复制保留已配置上限', () => {
    const form = defaultChannelForm('messages')
    expect(form.maxBranchConcurrency).toBe(3)
    expect(buildChannelPayload(form, 'messages', false).maxBranchConcurrency).toBe(3)
    const editor = useChannelEditor('messages')
    editor.loadChannelCopy({ ...source, maxBranchConcurrency: 7 }, 'messages')
    expect(editor.form.maxBranchConcurrency).toBe(7)
    editor.form.maxBranchConcurrency = '9'
    expect(editor.buildPayload(false).maxBranchConcurrency).toBe(9)
    for (const invalid of [0, -1, 1.5, '', null, NaN, Infinity]) {
      editor.form.maxBranchConcurrency = invalid
      expect(() => editor.buildPayload(false)).toThrow('大于零的整数')
    }
  })

  it('复制渠道时隔离原数据，并按目标协议清理专属引用', () => {
    const editor = useChannelEditor('messages')
    editor.loadChannelCopy(source, 'messages')
    expect(editor.form).toMatchObject({
      name: '供应商A (副本)',
      poolId: 'default',
      status: 'active',
      reasoningEffort: 'high',
      apiKeys: source.apiKeys,
      modelMapping: source.modelMapping,
      modelMappingChannels: source.modelMappingChannels
    })
    editor.form.apiKeys.push('sk-new-key')
    editor.form.modelMapping['*'].push('new-model')
    editor.form.modelMappingChannels['*']['external-model'] = 'new-channel'
    expect(source.apiKeys).toEqual(['sk-fixture-key'])
    expect(source.modelMapping?.['*']).toEqual(['local-model', 'external-model'])
    expect(source.modelMappingChannels?.['*']['external-model']).toBe('other-channel')
    expect(editor.buildPayload(false)).not.toHaveProperty('id')
    expect(editor.buildPayload(false)).not.toHaveProperty('status')

    const crossProtocol = useChannelEditor('responses')
    crossProtocol.loadChannelCopy(source, 'messages')
    expect(crossProtocol.form).toMatchObject({
      baseUrls: source.baseUrls,
      apiKeys: source.apiKeys,
      proxyMode: 'custom',
      proxyUrl: source.proxyUrl,
      poolId: 'default',
      visionCapable: true,
      visionLayerEnabled: false,
      visionLayerChannelId: '',
      reasoningEffort: 'inherit',
      modelMappingChannels: {},
      modelMapping: { '*': ['local-model'], sonnet: ['local-model'] },
      // 旧渠道没有显式顺序时复制后仍保留隐式默认匹配语义，不自动生成显式顺序
      modelMappingOrder: []
    })
  })

  it('旧渠道编辑无关字段时保持 modelMappingOrder 为空，不悄悄切换匹配语义', () => {
    const legacyChannel: Channel = {
      id: 'legacy-1',
      name: '旧渠道',
      index: 0,
      serviceType: 'claude',
      baseUrl: 'https://api.example.com',
      apiKeys: ['sk-1'],
      description: '旧描述',
      modelMapping: { demo: ['A'], 'demo-pro': ['B'] },
      modelMappingChannels: { 'demo-pro': { B: 'target-ch' } }
    }
    const editor = useChannelEditor('messages')
    editor.loadChannelData(legacyChannel)
    expect(editor.form.modelMappingOrder).toEqual([])

    // 仅修改无关字段（描述、并发）并保存
    editor.form.description = '新描述'
    editor.form.maxConcurrency = 8
    const payload = editor.buildPayload(true)
    expect(payload.description).toBe('新描述')
    expect(payload.modelMapping).toEqual({ demo: ['A'], 'demo-pro': ['B'] })
    expect(payload.modelMappingOrder).toEqual([])
    expect(payload.modelMappingChannels).toEqual({ 'demo-pro': { B: 'target-ch' } })

    // 显式指定顺序的渠道编辑后继续保留显式顺序
    editor.loadChannelData({
      ...legacyChannel,
      modelMappingOrder: ['demo-pro', 'demo']
    })
    expect(editor.form.modelMappingOrder).toEqual(['demo-pro', 'demo'])
    expect(editor.buildPayload(true).modelMappingOrder).toEqual(['demo-pro', 'demo'])
  })

  it('按协议转换模型字段并为 Images、Embeddings 和 Decisions 清空不适用映射', () => {
    for (const protocol of ['images', 'embeddings', 'decisions'] as const) {
      const editor = useChannelEditor(protocol)
      editor.loadChannelCopy(source, 'messages')
      expect(editor.form.modelMapping).toEqual({})
      expect(editor.form.modelMappingChannels).toEqual({})
      expect(editor.form.visionLayerEnabled).toBe(false)
      expect(editor.form.embeddingsDimensions).toBe(1024)
      expect(editor.form.responsesModel).toBe('')
    }
    const chat = useChannelEditor('chat')
    chat.loadChannelCopy(source, 'messages')
    expect(chat.form.defaultModel).toBe('local-model')
    const messages = useChannelEditor('messages')
    messages.loadChannelCopy(
      { ...source, modelMapping: {}, modelMappingChannels: {}, defaultModel: 'chat-model' },
      'chat'
    )
    expect(messages.form.modelMapping).toEqual({ '*': ['chat-model'] })
    chat.loadChannelCopy({ ...source, modelMapping: { '*': ['a', 'b'] }, modelMappingChannels: {} }, 'messages')
    expect(chat.form.defaultModel).toBe('')
  })

  it('保留对话思考策略和输出设置，编辑重置不污染原渠道', () => {
    const editor = useChannelEditor('messages')
    const channel: Channel = {
      name: '思考渠道',
      serviceType: 'gemini',
      baseUrl: '',
      apiKeys: [],
      index: 0,
      reasoningEffort: 'max',
      reasoningOutputMode: 'hide',
      parseEmbeddedReasoning: true,
      requireReasoningContent: true
    }
    expect(editor.form.reasoningOutputMode).toBe('preserve')
    editor.loadChannelData(channel)
    expect(editor.buildPayload(true)).toMatchObject({
      reasoningEffort: 'max',
      reasoningOutputMode: 'hide',
      parseEmbeddedReasoning: true
    })
    expect(editor.buildPayload(true)).not.toHaveProperty('requireReasoningContent')
    editor.form.reasoningEffort = 'none'
    expect(editor.buildPayload(true).reasoningEffort).toBe('none')
    editor.form.reasoningEffort = 'auto'
    expect(editor.buildPayload(true).reasoningEffort).toBe('auto')
    editor.form.reasoningOutputMode = 'preserve'
    editor.form.parseEmbeddedReasoning = false
    expect(channel.reasoningEffort).toBe('max')
    expect(channel.reasoningOutputMode).toBe('hide')
    expect(channel.requireReasoningContent).toBe(true)
    expect(editor.buildPayload(true)).toMatchObject({ reasoningOutputMode: 'preserve', parseEmbeddedReasoning: false })
    editor.resetForm()
    expect(editor.buildPayload(true)).toMatchObject({
      reasoningEffort: 'inherit',
      reasoningOutputMode: 'preserve',
      parseEmbeddedReasoning: false
    })
    expect(editor.buildPayload(false)).not.toHaveProperty('requireReasoningContent')
    for (const protocol of ['images', 'embeddings', 'decisions'] as const) {
      const form = defaultChannelForm(protocol)
      form.reasoningEffort = 'high'
      expect(buildChannelPayload(form, protocol, false).reasoningEffort).toBe('inherit')
    }
  })

  it('新建和旧渠道默认自动补全，完整地址模式保留端点差异', () => {
    const editor = useChannelEditor('images')
    const channel: Channel = {
      name: '完整地址渠道',
      serviceType: 'openai',
      index: 0,
      baseUrl: 'https://images.example/render/?size=1024%20px',
      apiKeys: ['fixture-key'],
      useFullUrl: true
    }
    expect(editor.form.useFullUrl).toBe(false)
    editor.loadChannelData(channel)
    expect(editor.buildPayload(true)).toMatchObject({ useFullUrl: true, baseUrl: channel.baseUrl })
    editor.form.useFullUrl = false
    expect(editor.buildPayload(true).useFullUrl).toBe(false)
    expect(channel.useFullUrl).toBe(true)
    editor.loadChannelData({ ...channel, useFullUrl: undefined })
    expect(editor.form.useFullUrl).toBe(false)
    editor.loadChannelData(channel)
    editor.resetForm()
    expect(editor.form.useFullUrl).toBe(false)

    const form = defaultChannelForm('images')
    Object.assign(form, {
      useFullUrl: true,
      baseUrls: [
        ' https://images.example/render/ ',
        'https://images.example/render',
        'https://images.example/render/',
        'https://backup.example/generate?mode=fast&size=1024%20px'
      ]
    })
    expect(buildChannelPayload(form, 'images', true).baseUrls).toEqual([
      'https://images.example/render/',
      'https://images.example/render',
      'https://backup.example/generate?mode=fast&size=1024%20px'
    ])
  })

  it('深拷贝编辑数据并规范化提交字段和渠道状态', () => {
    const channel: Channel = {
      name: '原渠道',
      serviceType: 'openai',
      index: 0,
      baseUrl: 'https://a.example',
      baseUrls: ['https://a.example', 'https://b.example'],
      apiKeys: ['key'],
      status: 'suspended',
      modelMapping: { source: ['target'] },
      modelMappingChannels: { source: { target: 'id-1' } },
      imagesExtraParams: { size: '"1024x1024"' }
    }
    const original = JSON.parse(JSON.stringify(channel)) as Channel
    const editor = useChannelEditor('images')
    editor.loadChannelData(channel)
    editor.form.apiKeys[0] = '新 key'
    editor.form.baseUrls.push('https://new.example')
    editor.form.modelMapping.source.push('新目标')
    editor.form.modelMappingChannels.source.target = 'id-2'
    editor.form.imagesExtraParams[0].value = '新参数'
    editor.resetForm()
    expect(channel).toEqual(original)
    expect(editor.form.apiKeys).toEqual([])
    expect(editor.form.modelMapping).toEqual({})

    const form = defaultChannelForm('messages')
    Object.assign(form, {
      name: '  渠道  ',
      serviceType: 'claude',
      website: '  ',
      proxyMode: 'custom',
      proxyUrl: ' http://proxy.example ',
      baseUrls: [' https://a.example/ ', 'https://a.example#/', '', 'https://b.example///#'],
      apiKeys: [' ', ' key-with-spaces ', 'key'],
      modelMapping: { ' source ': [' target ', 'target', ''], gone: [' '], ' ': ['unused'] },
      modelMappingOrder: ['gone', ' source ', 'gone'],
      modelMappingChannels: { source: { target: ' id-1 ', removed: 'id-2' }, gone: { stale: 'id-3' } }
    })
    const payload = buildChannelPayload(form, 'messages', false)
    expect(payload).toMatchObject({
      name: '渠道',
      website: '',
      proxyUrl: 'http://proxy.example',
      baseUrl: 'https://a.example',
      baseUrls: ['https://a.example', 'https://b.example'],
      apiKeys: [' key-with-spaces ', 'key'],
      modelMapping: { source: ['target'] },
      modelMappingChannels: { source: { target: 'id-1' } },
      // 顺序按归一化后的映射键修剪：失效键剔除、去重、缺失键追加
      modelMappingOrder: ['source']
    })
    expect(form.modelMapping[' source ']).toEqual([' target ', 'target', ''])
    expect(payload).not.toHaveProperty('status')

    const single = defaultChannelForm('responses')
    Object.assign(single, {
      baseUrl: ' https://single.example/# ',
      status: 'suspended',
      proxyUrl: 'http://stale.example'
    })
    expect(buildChannelPayload(single, 'responses', true)).toMatchObject({
      baseUrl: 'https://single.example',
      proxyUrl: '',
      status: 'suspended',
      visionCapable: true
    })
    expect(buildChannelPayload(single, 'responses', true)).not.toHaveProperty('baseUrls')
    expect(buildChannelPayload(single, 'responses', false)).not.toHaveProperty('status')
  })

  it('Images 规范化主模型与 GIF 输出设置，并保留历史帧参数', () => {
    const form = defaultChannelForm('images')
    Object.assign(form, {
      serviceType: 'responses',
      responsesModel: ' gpt-main ',
      defaultModel: 'unused',
      imagesForceNonStream: true,
      lowQuality: true,
      visionCapable: true,
      excludeFromConversation: true,
      visionLayerEnabled: true,
      visionLayerChannelId: 'id-1',
      visionLayerModel: 'vision',
      injectDummyThoughtSignature: true,
      stripThoughtSignature: true,
      disablePromptCacheKey: true,
      modelMapping: { image: ['image-target'] }
    })
    expect(buildChannelPayload(form, 'images', true, { size: '"1024x1024"' })).toMatchObject({
      responsesModel: 'gpt-main',
      defaultModel: '',
      imagesForceNonStream: true,
      imagesExtraParams: { size: '"1024x1024"' },
      lowQuality: false,
      visionCapable: false,
      excludeFromConversation: false,
      visionLayerEnabled: false,
      visionLayerChannelId: '',
      visionLayerModel: '',
      injectDummyThoughtSignature: false,
      stripThoughtSignature: false,
      disablePromptCacheKey: false,
      modelMapping: { image: ['image-target'] }
    })

    const editor = useChannelEditor('images')
    const gif: Channel = {
      name: 'GIF 渠道',
      serviceType: 'responses',
      index: 0,
      baseUrl: 'https://api.example',
      apiKeys: ['fixture'],
      imagesOutputFormat: 'gif',
      imagesFrameCount: 9,
      imagesFrameDurationMs: 200
    }
    editor.loadChannelData(gif)
    editor.form.imagesFrameCount = '12'
    expect(editor.buildPayload(true)).toMatchObject({
      imagesOutputFormat: 'gif',
      imagesFrameCount: 12,
      imagesFrameDurationMs: 200
    })
    expect(gif.imagesFrameCount).toBe(9)
    editor.form.imagesOutputFormat = 'png'
    expect(editor.buildPayload(true)).toMatchObject({
      imagesOutputFormat: 'png',
      imagesFrameCount: 0,
      imagesFrameDurationMs: 0
    })
    editor.form.imagesOutputFormat = ''
    expect(editor.buildPayload(true)).toMatchObject({
      imagesOutputFormat: '',
      imagesFrameCount: 0,
      imagesFrameDurationMs: 0
    })
    editor.resetForm()
    expect(editor.form.imagesOutputFormat).toBe('')
    for (const [frameCount, frameDurationMs] of [
      [12, 100],
      [-1, 10]
    ]) {
      editor.loadChannelData({
        name: 'GIF 渠道',
        serviceType: 'responses',
        index: 0,
        baseUrl: '',
        apiKeys: [],
        imagesOutputFormat: 'gif',
        imagesFrameCount: frameCount,
        imagesFrameDurationMs: frameDurationMs
      })
      expect(editor.form.imagesFrameCount).toBe(frameCount)
      expect(editor.form.imagesFrameDurationMs).toBe(frameDurationMs)
    }
  })
})
