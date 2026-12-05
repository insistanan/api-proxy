import { describe, expect, it } from 'vitest'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { GatewaySettings } from '@/types'
import { useGatewaySettings } from '@/features/settings/composables/useGatewaySettings'

describe('正文输出空闲超时校验', () => {
  it.each([
    [60, 60, true],
    [61, 60, '不能超过流式空闲超时'],
    [29, 60, '请输入 30 至 3600 之间的整数']
  ])('正文 %i 秒、流式空闲 %i 秒时校验结果为 %s', (content, streamIdle, expected) => {
    setActivePinia(createPinia())
    const editor = useGatewaySettings(ref(false), ref(false))
    editor.gateway.value = { streamIdleTimeout: streamIdle, streamContentIdleTimeout: content } as GatewaySettings
    const field = editor.gatewayNumberFields.find(item => item.key === 'streamContentIdleTimeout')!
    expect(editor.fieldRule(field)(content)).toBe(expected)
  })
})
