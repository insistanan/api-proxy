// 通用自定义上游参数：前端编译规则与渠道提交载荷。
import { describe, expect, it } from 'vitest'
import { compileChannelExtraParams } from '@/features/channels/utils/channelExtraParams'
import {
  buildChannelPayload,
  defaultChannelForm,
  useChannelEditor
} from '@/features/channels/composables/useChannelEditor'
import type { Channel } from '@/types'

describe('compileChannelExtraParams', () => {
  it('去除首尾空白并保留点号路径', () => {
    const { params, error } = compileChannelExtraParams([
      { key: ' seed ', value: ' 7 ' },
      { key: 'generationConfig.topK', value: '40' }
    ])
    expect(error).toBe('')
    expect(params).toEqual({ seed: '7', 'generationConfig.topK': '40' })
  })

  it.each([
    ['空键', [{ key: ' ', value: '1' }]],
    ['保留字段', [{ key: 'model', value: 'x' }]],
    ['保留字段子路径', [{ key: 'messages.0', value: 'x' }]],
    ['通配符', [{ key: 'a.*', value: '1' }]],
    ['空路径段', [{ key: 'a..b', value: '1' }]],
    [
      '重复',
      [
        { key: 'seed', value: '1' },
        { key: ' seed', value: '2' }
      ]
    ],
    [
      '互为前缀',
      [
        { key: 'reasoning', value: '{}' },
        { key: 'reasoning.summary', value: '"auto"' }
      ]
    ],
    ['非法 JSON', [{ key: 'x', value: '{bad' }]]
  ])('拒绝%s', (_name, rows) => {
    const result = compileChannelExtraParams(rows)
    expect(result.error).not.toBe('')
    expect(result.params).toEqual({})
  })
})

describe('渠道载荷中的 extraParams', () => {
  it('对话协议携带参数，空对象用于清除，其他协议不携带', () => {
    expect(buildChannelPayload(defaultChannelForm('chat'), 'chat', true, undefined, { seed: '7' })).toMatchObject({
      extraParams: { seed: '7' }
    })
    expect(buildChannelPayload(defaultChannelForm('gemini'), 'gemini', true)).toMatchObject({ extraParams: {} })
    for (const type of ['images', 'embeddings', 'decisions'] as const) {
      expect(buildChannelPayload(defaultChannelForm(type), type, true, undefined, { seed: '7' })).not.toHaveProperty(
        'extraParams'
      )
    }
  })

  it('载入编辑目标时还原为行，非对话协议清空', () => {
    const channel: Channel = {
      name: 'c',
      serviceType: 'openai',
      index: 0,
      baseUrl: 'https://api.example',
      apiKeys: ['k'],
      extraParams: { seed: '7' }
    }
    const chat = useChannelEditor('chat')
    chat.loadChannelData(channel)
    expect(chat.form.extraParams).toEqual([{ key: 'seed', value: '7' }])
    const images = useChannelEditor('images')
    images.loadChannelData(channel)
    expect(images.form.extraParams).toEqual([])
  })
})
