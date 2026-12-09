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
  const text = root.textContent ?? ''
  app.unmount()
  return text
}

describe('性能指标展示', () => {
  it('四项指标齐全并格式化', async () => {
    const text = await render({ ttftMs: 1234, totalMs: 5678, outputTokens: 42, tokensPerSecond: 12.34, reasoningTokens: 0 })
    expect(text).toContain('首字延迟')
    expect(text).toContain('1.23s')
    expect(text).toContain('吐字速度')
    expect(text).toContain('12.3 tok/s')
    expect(text).toContain('总耗时')
    expect(text).toContain('5.68s')
    expect(text).toContain('输出')
    expect(text).toContain('42 tokens')
  })

  it('缺少首字与用量时仍显示四项并标注占位', async () => {
    const text = await render({ ttftMs: null, totalMs: 900, outputTokens: null, tokensPerSecond: null, reasoningTokens: null })
    expect(text).toContain('首字延迟—')
    expect(text).toContain('吐字速度不可用')
    expect(text).toContain('输出不可用')
    expect(text).toContain('总耗时0.90s')
  })
})
