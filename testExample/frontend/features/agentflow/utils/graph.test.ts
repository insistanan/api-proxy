import { describe, expect, it } from 'vitest'
import { agentAvailability } from '@/features/agentflow/utils/graph'
import type { InstalledAgent } from '@/types/agent-flow'

const agent: InstalledAgent = {
  id: 'example',
  displayName: '示例客户端',
  installed: true,
  managed: false,
  defaultThinkingLevel: 'high',
  thinkingLevels: [],
  models: []
}

describe('编排客户端检测结果', () => {
  it.each(['暂无受管执行驱动', '请启用通用副本', '请升级编排 Skill', '需要 Python 3.10'])(
    '直接展示原因：%s',
    skillError => {
      expect(agentAvailability({ ...agent, skillError })).toBe(skillError)
    }
  )

  it('区分版本探测失败、未找到命令与已准入', () => {
    expect(agentAvailability({ ...agent, installed: false, versionError: '查询超时' })).toBe('查询超时')
    expect(agentAvailability({ ...agent, installed: false })).toContain('未安装')
    expect(agentAvailability({ ...agent, managed: true })).toBe('可调度')
  })
})
