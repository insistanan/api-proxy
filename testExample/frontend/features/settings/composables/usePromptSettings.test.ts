import { ref } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { settingsApi } from '@/api/settings'
import { usePromptSettings } from '@/features/settings/composables/usePromptSettings'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('usePromptSettings 批量应用逐目标状态', () => {
  it('区分已完成、已写入待核对与未写入目标', async () => {
    vi.spyOn(settingsApi, 'applyPromptToAllAgents').mockResolvedValue({
      success: false,
      results: [
        { agent: 'claude-code', displayName: 'Claude Code', path: '/a', success: true },
        {
          agent: 'codex',
          displayName: 'Codex',
          path: '/b',
          success: false,
          committed: true,
          error: '保存提示词失败: sync dir failed'
        },
        {
          agent: 'opencode',
          displayName: 'OpenCode',
          path: '/c',
          success: false,
          error: '文件已被外部修改'
        }
      ]
    })

    const editor = usePromptSettings(ref(false), ref(false))
    editor.applySaved([{ version: 'v1', note: '', content: 'hello', updatedAt: 1 }], 'v1')

    await editor.applyToAllAgents()

    expect(editor.lastApplyResults.value).toHaveLength(3)
    expect(editor.promptNotice.value?.type).toBe('warning')
    expect(editor.promptNotice.value?.message).toContain('已完成 1/3 个 Agent')
    expect(editor.promptNotice.value?.message).toContain('已写入待核对（1 个')
    expect(editor.promptNotice.value?.message).toContain('Codex')
    expect(editor.promptNotice.value?.message).toContain('未写入（1 个')
    expect(editor.promptNotice.value?.message).toContain('OpenCode')

    vi.mocked(settingsApi.applyPromptToAllAgents).mockRejectedValueOnce(new TypeError('network down'))
    await editor.applyToAllAgents()
    expect(editor.lastApplyResults.value).toEqual([])
    expect(editor.promptNotice.value?.type).toBe('warning')
    expect(editor.promptNotice.value?.message).toContain('无法确认')
  })
})
