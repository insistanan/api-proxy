import { ref, type Ref } from 'vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import type { AgentPromptApplyResult, PromptEntry } from '@/types'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import { settingsApi } from '@/api/settings'
import { ApiError, apiErrorText } from '@/shared/services/http'

export function usePromptSettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const promptEntries = ref<PromptEntry[]>([])
  const savedActiveVersion = ref('')
  const promptActiveVersion = ref('')
  // 选中条目按对象引用而非版本号定位：重命名版本号时编辑器不会失焦丢失
  const selectedPromptEntry = ref<PromptEntry | null>(null)
  const promptNotice = ref<Notice>(null)
  const applyingAll = ref(false)
  const lastApplyResults = ref<AgentPromptApplyResult[]>([])
  const { dirty: promptsDirty, markSaved } = useDraftSnapshot(() => [promptEntries.value, promptActiveVersion.value])

  const promptEntryTitle = (entry: PromptEntry): string => entry.version + (entry.note ? ` · ${entry.note}` : '')

  const formatPromptTime = (millis: number): string => formatDateTimeOr(millis, '从未保存')

  const addPromptVersion = () => {
    const entry: PromptEntry = { version: '', note: '', content: '', updatedAt: 0 }
    promptEntries.value.push(entry)
    selectedPromptEntry.value = entry
  }

  const removePromptVersion = () => {
    const entry = selectedPromptEntry.value
    if (!entry) return
    promptEntries.value = promptEntries.value.filter(item => item !== entry)
    if (promptActiveVersion.value === entry.version) promptActiveVersion.value = ''
    selectedPromptEntry.value = promptEntries.value[0] ?? null
  }

  const setActivePromptVersion = () => {
    const entry = selectedPromptEntry.value
    if (entry) promptActiveVersion.value = entry.version
  }

  const validatePromptsForSave = (): string | null => {
    const seen = new Set<string>()
    for (const entry of promptEntries.value) {
      if (!entry.version) return '存在版本号为空的条目，请补全版本号'
      if (seen.has(entry.version)) return `版本号「${entry.version}」重复`
      seen.add(entry.version)
    }
    if (promptActiveVersion.value && !seen.has(promptActiveVersion.value)) {
      return `生效版本「${promptActiveVersion.value}」不存在，请重新选择`
    }
    return null
  }

  // 保存后服务端会修整条目并更新时间，选中项从返回的条目中重新定位。
  function applySaved(entries: PromptEntry[], activeVersion: string) {
    promptEntries.value = entries
    promptActiveVersion.value = activeVersion
    savedActiveVersion.value = activeVersion
    selectedPromptEntry.value =
      promptEntries.value.find(entry => entry.version === activeVersion) ?? promptEntries.value[0] ?? null
    markSaved()
  }

  // 把编辑器里当前版本的正文写入全部 Agent；未保存的编辑也会一并下发。
  const applyToAllAgents = async () => {
    const entry = selectedPromptEntry.value
    if (applyingAll.value || !entry) return
    if (!entry.content.trim()) {
      promptNotice.value = { type: 'error', message: '提示词内容为空，不能应用到所有 Agent' }
      return
    }
    promptNotice.value = null
    applyingAll.value = true
    lastApplyResults.value = []
    try {
      const result = await settingsApi.applyPromptToAllAgents({ content: entry.content })
      lastApplyResults.value = result.results
      const succeeded = result.results.filter(item => item.success)
      const committedPending = result.results.filter(item => !item.success && item.committed)
      const failed = result.results.filter(item => !item.success && !item.committed)
      if (committedPending.length === 0 && failed.length === 0) {
        promptNotice.value = {
          type: 'success',
          message: `已写入全部 ${result.results.length} 个 Agent 的全局提示词文件（原文件已自动备份）`
        }
      } else {
        const parts = [`已完成 ${succeeded.length}/${result.results.length} 个 Agent`]
        if (committedPending.length > 0) {
          const detail = committedPending.map(item => `${item.displayName}：${item.error || '收尾失败'}`).join('；')
          parts.push(`已写入待核对（${committedPending.length} 个，请核对文件勿盲目重试）：${detail}`)
        }
        if (failed.length > 0) {
          const detail = failed.map(item => `${item.displayName}：${item.error || '写入失败'}`).join('；')
          parts.push(`未写入（${failed.length} 个，可单独处理）：${detail}`)
        }
        promptNotice.value = {
          type: 'warning',
          message: parts.join('；')
        }
      }
    } catch (error) {
      promptNotice.value =
        error instanceof ApiError && error.code !== 'INVALID_RESPONSE' && !error.committed
          ? { type: 'error', message: '应用到所有 Agent 失败：' + apiErrorText(error) }
          : {
              type: 'warning',
              message: '无法确认各 Agent 的写入结果，请先核对提示词文件，避免重复写入。' + apiErrorText(error)
            }
    } finally {
      applyingAll.value = false
    }
  }

  const savePromptSettings = settingsSaver(
    saving,
    reloadRequired,
    promptNotice
  )(async () => {
    const validationError = validatePromptsForSave()
    if (validationError) {
      promptNotice.value = { type: 'error', message: validationError }
      return
    }
    const saved = await updateSettingsSection(
      'prompts',
      { entries: promptEntries.value, activeVersion: promptActiveVersion.value },
      '提示词'
    )
    applySaved(saved.entries, saved.activeVersion)
    promptNotice.value = { type: 'success', message: '通用提示词已保存' }
  })

  return {
    applySaved,
    promptEntries,
    savedActiveVersion,
    promptActiveVersion,
    selectedPromptEntry,
    promptNotice,
    promptEntryTitle,
    promptsDirty,
    formatPromptTime,
    addPromptVersion,
    removePromptVersion,
    setActivePromptVersion,
    applyToAllAgents,
    applyToAllBusy: applyingAll,
    lastApplyResults,
    savePromptSettings,
    saving
  }
}
