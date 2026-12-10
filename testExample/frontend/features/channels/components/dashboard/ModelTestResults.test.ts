// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, h } from 'vue'
import ModelTestResults from '@/features/channels/components/dashboard/ModelTestResults.vue'
import type { ModelTestRecord } from '@/types/model-test'

const cleanup: Array<() => void> = []
afterEach(() => cleanup.splice(0).forEach(fn => fn()))

function mount(records: ModelTestRecord[]) {
  const host = document.createElement('div')
  const app = createApp({ render: () => h(ModelTestResults, { records }) })
  app.mount(host)
  cleanup.push(() => app.unmount())
  return host
}

describe('模型列表的快捷测试记录', () => {
  it('分开显示默认档位与 high 的能力和最近一次实测性能', () => {
    const base: ModelTestRecord = { protocol: 'messages', channelId: 'a', model: 'm', effort: '', kind: 'vision', status: 'passed', testedAt: 100 }
    const host = mount([
      base,
      { ...base, effort: 'high', kind: 'thinking', status: 'unverified', testedAt: 200 },
      { ...base, kind: 'speed', testedAt: 300, telemetry: { ttftMs: 1000, totalMs: 3000, tokensPerSecond: 12.5, outputTokens: 25, reasoningTokens: null } }
    ])
    const sections = [...host.querySelectorAll('section')]
    expect(sections).toHaveLength(2)
    expect(sections[0]?.textContent).toContain('模型默认档位')
    expect(sections[0]?.textContent).toContain('视觉：通过')
    expect(sections[0]?.textContent).toContain('首字 1.00s · 12.5 tok/s · 总 3.00s')
    expect(sections[1]?.textContent).toContain('high')
    expect(sections[1]?.textContent).toContain('思考：未验证')
    expect(sections[1]?.textContent).not.toContain('视觉')
  })

  it('缺少性能数据不显示估算值', () => {
    const host = mount([{ protocol: 'chat', channelId: 'a', model: 'm', effort: '', kind: 'speed', status: 'passed', testedAt: 100,
      telemetry: { ttftMs: null, totalMs: 3000, tokensPerSecond: null, outputTokens: null, reasoningTokens: null } }])
    expect(host.textContent).toContain('首字 — · 速度不可用 · 总 3.00s')
    expect(mount([]).textContent).toContain('尚未测试')
  })
})
