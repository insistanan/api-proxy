// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import TestTelemetry from '@/features/channels/components/dashboard/TestTelemetry.vue'
import type { TestTelemetry as Telemetry } from '@/features/channels/services/channel-probe'

async function render(value: Telemetry) {
  const root = document.createElement('div')
  const app = createApp({ render: () => h(TestTelemetry, { value }) })
  app.mount(root)
  await nextTick()
  const values = Array.from(root.querySelectorAll('dd'), cell => cell.textContent)
  app.unmount()
  return values
}

describe('性能指标展示', () => {
  it('四项指标齐全并格式化', async () => {
    const values = await render({
      ttftMs: 1234,
      totalMs: 5678,
      outputTokens: 42,
      tokensPerSecond: 12.34,
      reasoningTokens: 0
    })
    expect(values).toEqual(['1.23s', '12.3 tok/s', '5.68s', '42 tokens'])
  })

  it('缺少首字与用量时仍显示四项并标注占位', async () => {
    const values = await render({
      ttftMs: null,
      totalMs: 900,
      outputTokens: null,
      tokensPerSecond: null,
      reasoningTokens: null
    })
    expect(values).toEqual(['—', '不可用', '0.90s', '不可用'])
  })

  it('零值保留数值与各自单位', async () => {
    const values = await render({ ttftMs: 0, totalMs: 0, outputTokens: 0, tokensPerSecond: 0, reasoningTokens: 0 })
    expect(values).toEqual(['0.00s', '0.0 tok/s', '0.00s', '0 tokens'])
  })
})
