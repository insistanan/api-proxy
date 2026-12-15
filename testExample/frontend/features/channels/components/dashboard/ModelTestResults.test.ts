// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, h } from 'vue'
import ModelTestResults from '@/features/channels/components/dashboard/ModelTestResults.vue'
import type { ModelTestRecord } from '@/types/model-test'

const cleanup: Array<() => void> = []
afterEach(() => cleanup.splice(0).forEach(fn => fn()))

function mount(records: ModelTestRecord[], detailed = false) {
  const host = document.createElement('div')
  const app = createApp({ render: () => h(ModelTestResults, { records, detailed }) })
  app.mount(host)
  cleanup.push(() => app.unmount())
  return host
}

const base: ModelTestRecord = {
  protocol: 'messages',
  channelId: 'a',
  model: 'm',
  effort: '',
  kind: 'vision',
  status: 'passed',
  testedAt: 100
}
const telemetry = { ttftMs: 1000, totalMs: 3000, tokensPerSecond: 12.5, outputTokens: 25, reasoningTokens: null }

describe('模型列表的快捷测试记录', () => {
  it('优先展示同档位的专门测速，后续消息和无正文的工具测试不会覆盖它', () => {
    const host = mount([
      base,
      { ...base, effort: 'high', kind: 'thinking', status: 'unverified', testedAt: 200 },
      { ...base, kind: 'speed', telemetry },
      { ...base, kind: 'message', testedAt: 300, telemetry: { ...telemetry, tokensPerSecond: 20 } },
      { ...base, kind: 'tools', testedAt: 400, telemetry: { ...telemetry, ttftMs: null, tokensPerSecond: null } }
    ])
    const sections = [...host.querySelectorAll('section')]
    expect(sections).toHaveLength(2)
    expect(sections[0]?.querySelector('[aria-label="视觉：通过"]')).toBeTruthy()
    expect(sections[0]?.textContent).toContain('12.5/s')
    expect(sections[1]?.textContent).toContain('high')
    expect(sections[1]?.querySelector('[aria-label="思考：未验证"]')).toBeTruthy()
    expect(sections[1]?.textContent).not.toContain('12.5/s')
  })

  it('无有效专门测速时使用最近的实测速度，缺用量不估算', () => {
    const empty: ModelTestRecord = {
      ...base,
      kind: 'speed',
      testedAt: 300,
      telemetry: { ...telemetry, tokensPerSecond: null, outputTokens: null }
    }
    expect(mount([empty, { ...base, kind: 'message', telemetry }]).textContent).toContain('12.5/s')
    const summary = mount([empty])
    expect(summary.textContent).toContain('—')
    expect(summary.textContent).not.toContain('/s')
    expect(mount([]).textContent).toContain('尚未测试')
  })

  it('指纹摘要只显示第一候选，明细保留全部排名和分数', () => {
    const results = ['alpha', 'beta', 'gamma', 'delta'].map((model, index) => ({
      model,
      display_name: model,
      family_name: 'series',
      score: 4 - index,
      probability: null
    }))
    const fingerprint: ModelTestRecord = {
      ...base,
      kind: 'fingerprint',
      analysis: {
        results,
        decision: 'scored',
        used_outputs: 3,
        prediction_name: 'alpha',
        probability_status: '',
        evidence: { reason: '' }
      }
    }
    const summary = mount([fingerprint])
    expect(summary.textContent).toContain('alpha')
    expect(summary.textContent).not.toContain('beta')
    const details = mount([fingerprint], true)
    expect(details.querySelectorAll('li')).toHaveLength(4)
    expect(details.textContent).toContain('delta')
    expect(details.textContent).toContain('1.000')
  })
})
