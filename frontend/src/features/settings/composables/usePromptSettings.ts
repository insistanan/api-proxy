import { computed, ref, type Ref } from 'vue'
import { api } from '@/api'
import type { PromptEntry } from '@/types'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import { reportSettingsSaveError, requireSavedSection } from '@/features/settings/composables/reportSettingsSaveError'
import { formatDateTime } from '@/shared/utils/datetime'

export function usePromptSettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const promptEntries = ref<PromptEntry[]>([])
  const promptActiveVersion = ref('')
  // 选中条目按对象引用而非版本号定位：重命名版本号时编辑器不会失焦丢失
  const selectedPromptEntry = ref<PromptEntry | null>(null)
  const savedPromptsSnapshot = ref('')
  const savedPromptActiveVersion = ref('')
  const promptNotice = ref<Notice>(null)

  const promptEntryTitle = (entry: PromptEntry): string => entry.version + (entry.note ? ` · ${entry.note}` : '')

  const promptsDirty = computed(() => JSON.stringify(promptEntries.value) !== savedPromptsSnapshot.value || promptActiveVersion.value !== savedPromptActiveVersion.value)

  const formatPromptTime = (millis: number): string => {
    if (!millis) return '从未保存'
    return formatDateTime(millis)
  }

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
    savedPromptActiveVersion.value = activeVersion
    selectedPromptEntry.value = promptEntries.value.find(entry => entry.version === activeVersion) ?? promptEntries.value[0] ?? null
    savedPromptsSnapshot.value = JSON.stringify(promptEntries.value)
  }

  const savePromptSettings = async () => {
    if (saving.value || reloadRequired.value) return
    promptNotice.value = null
    const validationError = validatePromptsForSave()
    if (validationError) {
      promptNotice.value = { type: 'error', message: validationError }
      return
    }
    saving.value = true
    try {
      const settings = await api.updateSettings({
        prompts: { entries: promptEntries.value, activeVersion: promptActiveVersion.value }
      })
      const saved = requireSavedSection(settings.prompts, '提示词')
      applySaved(saved.entries, saved.activeVersion)
      promptNotice.value = { type: 'success', message: '通用提示词已保存' }
    } catch (error) {
      promptNotice.value = reportSettingsSaveError(error, reloadRequired)
    } finally {
      saving.value = false
    }
  }

  return {
    applySaved,
    promptEntries,
    promptActiveVersion,
    selectedPromptEntry,
    savedPromptsSnapshot,
    savedPromptActiveVersion,
    promptNotice,
    promptEntryTitle,
    promptsDirty,
    formatPromptTime,
    addPromptVersion,
    removePromptVersion,
    setActivePromptVersion,
    savePromptSettings,
    saving
  }
}
