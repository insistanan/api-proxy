import { ref } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { usePromptSettings } from '@/features/settings/composables/usePromptSettings'

const updateSettings = vi.hoisted(() => vi.fn())
vi.mock('@/api', () => ({ api: { updateSettings } }))

describe('提示词设置保存', () => {
  it('用服务端版本回填；下一次保存缺少回执时保留草稿并阻止重复提交', async () => {
    const reloadRequired = ref(false)
    const editor = usePromptSettings(ref(false), reloadRequired)
    const entry = { version: '初稿', note: '', content: '', updatedAt: 0 }
    editor.applySaved([entry], entry.version)
    editor.promptEntries.value[0].note = '修订'
    updateSettings.mockResolvedValueOnce({
      prompts: { activeVersion: entry.version, entries: [{ ...entry, note: '修订', updatedAt: 1 }] }
    })
    await editor.savePromptSettings()
    expect(editor.promptsDirty.value).toBe(false)
    expect(editor.selectedPromptEntry.value?.updatedAt).toBe(1)

    editor.promptEntries.value[0].note = '待核对'
    updateSettings.mockResolvedValueOnce({})
    await editor.savePromptSettings()
    expect(reloadRequired.value).toBe(true)
    expect(editor.promptNotice.value?.type).toBe('warning')
    expect(editor.promptsDirty.value).toBe(true)
    expect(editor.selectedPromptEntry.value?.note).toBe('待核对')
    await editor.savePromptSettings()
    expect(updateSettings).toHaveBeenCalledTimes(2)
  })
})
