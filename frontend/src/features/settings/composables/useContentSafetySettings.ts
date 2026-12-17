import { ref, type Ref } from 'vue'
import { settingsApi } from '@/api/settings'
import { settingsSaver } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import {
  defaultContentSafety,
  normalizeContentSafety,
  validateContentSafetyForSave
} from '@/features/settings/utils/contentSafetyForm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { ApiError, apiErrorText } from '@/shared/services/http'
import type { ContentSafetySettings } from '@/types'

export interface ContentSafetyConflictState {
  changes: string[]
  serverSettings: ContentSafetySettings | null
  serverRevision: string
  refreshing: boolean
  refreshError: string
}

/** 对比载入基线与服务端最新内容安全配置，生成简明的变化摘要供用户核对。 */
export function describeContentSafetyChanges(baseline: ContentSafetySettings, latest: ContentSafetySettings): string[] {
  const changes: string[] = []
  if (baseline.enabled !== latest.enabled) {
    changes.push(`总开关：${latest.enabled ? '已启用' : '已关闭'}`)
  }
  if (baseline.sensitiveData.mode !== latest.sensitiveData.mode) {
    changes.push(`敏感数据处置：${latest.sensitiveData.mode === 'mask' ? '可逆脱敏' : '阻断'}`)
  }
  if (baseline.allowlist.enabled !== latest.allowlist.enabled) {
    changes.push(`放行字面量开关：${latest.allowlist.enabled ? '已启用' : '已关闭'}`)
  }
  const baseEntries = new Set(baseline.allowlist.entries)
  const latestEntries = new Set(latest.allowlist.entries)
  const added = latest.allowlist.entries.filter(entry => !baseEntries.has(entry))
  const removed = baseline.allowlist.entries.filter(entry => !latestEntries.has(entry))
  if (added.length > 0) {
    const preview = added.slice(0, 3).join('、')
    const suffix = added.length > 3 ? ` 等 ${added.length} 条` : ''
    changes.push(`精确放行值新增：${preview}${suffix}`)
  }
  if (removed.length > 0) {
    const preview = removed.slice(0, 3).join('、')
    const suffix = removed.length > 3 ? ` 等 ${removed.length} 条` : ''
    changes.push(`精确放行值移除：${preview}${suffix}`)
  }
  const basePatterns = new Set(baseline.allowlist.patterns)
  const latestPatterns = new Set(latest.allowlist.patterns)
  const addedPatterns = latest.allowlist.patterns.filter(pattern => !basePatterns.has(pattern))
  const removedPatterns = baseline.allowlist.patterns.filter(pattern => !latestPatterns.has(pattern))
  if (addedPatterns.length > 0) {
    const preview = addedPatterns.slice(0, 3).join('、')
    const suffix = addedPatterns.length > 3 ? ` 等 ${addedPatterns.length} 条` : ''
    changes.push(`通配放行模式新增：${preview}${suffix}`)
  }
  if (removedPatterns.length > 0) {
    const preview = removedPatterns.slice(0, 3).join('、')
    const suffix = removedPatterns.length > 3 ? ` 等 ${removedPatterns.length} 条` : ''
    changes.push(`通配放行模式移除：${preview}${suffix}`)
  }
  if (JSON.stringify(baseline.whitelist) !== JSON.stringify(latest.whitelist)) {
    changes.push('工具名白名单已更新')
  }
  if (JSON.stringify(baseline.sensitiveInfo) !== JSON.stringify(latest.sensitiveInfo)) {
    changes.push('个人信息检测规则已更新')
  }
  if (JSON.stringify(baseline.credential) !== JSON.stringify(latest.credential)) {
    changes.push('凭据检测规则已更新')
  }
  if (JSON.stringify(baseline.dangerousCmd) !== JSON.stringify(latest.dangerousCmd)) {
    changes.push('危险命令与 AI 闸门规则已更新')
  }
  if (JSON.stringify(baseline.customRules) !== JSON.stringify(latest.customRules)) {
    changes.push('自定义检测规则已更新')
  }
  if (changes.length === 0) {
    changes.push('服务端内容安全配置已发生变化，请核对最新配置。')
  }
  return changes
}

export function useContentSafetySettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>, blocked?: () => boolean) {
  const contentSafety = ref<ContentSafetySettings>(defaultContentSafety())
  const baseline = ref<ContentSafetySettings>(defaultContentSafety())
  const savedRevision = ref('')
  const notice = ref<Notice>(null)
  const conflict = ref<ContentSafetyConflictState | null>(null)
  const { dirty, markSaved } = useDraftSnapshot(() => contentSafety.value)

  function applySaved(saved: ContentSafetySettings, revision?: string) {
    const normalized = normalizeContentSafety(saved)
    contentSafety.value = normalized
    baseline.value = normalizeContentSafety(saved)
    savedRevision.value = revision ?? ''
    conflict.value = null
    markSaved()
  }

  async function refreshConflictSnapshot() {
    if (!conflict.value) {
      conflict.value = {
        changes: [],
        serverSettings: null,
        serverRevision: '',
        refreshing: true,
        refreshError: ''
      }
    } else {
      conflict.value = { ...conflict.value, refreshing: true, refreshError: '' }
    }
    try {
      const latest = await settingsApi.getSettings()
      if (!latest.contentSafety) {
        throw new Error('服务端未返回内容安全设置')
      }
      if (!latest.contentSafetyRevision) throw new Error('缺少内容安全设置版本，请重新加载设置')
      const normalized = normalizeContentSafety(latest.contentSafety)
      conflict.value = {
        changes: describeContentSafetyChanges(baseline.value, normalized),
        serverSettings: normalized,
        serverRevision: latest.contentSafetyRevision,
        refreshing: false,
        refreshError: ''
      }
    } catch (error) {
      conflict.value = {
        changes: conflict.value?.changes ?? [],
        serverSettings: null,
        serverRevision: '',
        refreshing: false,
        refreshError: apiErrorText(error)
      }
    }
  }

  /** 仅用服务端最新生效的内容安全配置覆盖本分类，保留其他设置分类的未保存草稿。 */
  async function adoptServerSettings() {
    if (saving.value || conflict.value?.refreshing || blocked?.()) return
    if (!conflict.value?.serverSettings) await refreshConflictSnapshot()
    if (conflict.value?.serverSettings) {
      applySaved(conflict.value.serverSettings, conflict.value.serverRevision)
      notice.value = { type: 'success', message: '已加载服务端最新内容安全配置，请重新确认需要保留的修改。' }
    }
  }

  const saveContentSafetySettings = settingsSaver(
    saving,
    reloadRequired,
    notice
  )(async () => {
    if (!savedRevision.value) {
      notice.value = { type: 'error', message: '缺少内容安全设置版本，请重新加载设置后再保存。' }
      return
    }
    const settingsToSave = normalizeContentSafety(contentSafety.value)
    settingsToSave.dangerousCmd.aiGate.model = settingsToSave.dangerousCmd.aiGate.model?.trim() ?? ''
    if (settingsToSave.enabled) settingsToSave.sensitiveWord.enabled = false
    const validationError = validateContentSafetyForSave(settingsToSave)
    if (validationError) {
      notice.value = { type: 'error', message: validationError }
      return
    }
    try {
      const response = await settingsApi.updateSettings({
        contentSafety: settingsToSave,
        expectedContentSafetyRevision: savedRevision.value
      })
      const saved = response.contentSafety
      if (!saved) {
        throw new ApiError('服务端未返回内容安全设置', 200, undefined, 'INVALID_RESPONSE', true)
      }
      if (!response.contentSafetyRevision) {
        throw new ApiError('服务端未返回内容安全设置版本', 200, undefined, 'INVALID_RESPONSE', true)
      }
      applySaved(saved, response.contentSafetyRevision)
      if (typeof window !== 'undefined') {
        window.dispatchEvent(
          new CustomEvent('gate-config-changed', {
            detail: {
              enabled: Boolean(saved.enabled && saved.dangerousCmd?.enabled && saved.dangerousCmd?.aiGate?.enabled)
            }
          })
        )
      }
      notice.value = { type: 'success', message: '内容安全设置已保存' }
    } catch (error) {
      if (error instanceof ApiError && !error.committed && (error.status === 409 || error.code === 'CONFIG_CONFLICT')) {
        notice.value = { type: 'warning', message: apiErrorText(error) }
        await refreshConflictSnapshot()
        return
      }
      throw error
    }
  }, blocked)

  return {
    contentSafety,
    dirty,
    notice,
    conflict,
    savedRevision,
    applySaved,
    saveContentSafetySettings,
    refreshConflictSnapshot,
    adoptServerSettings
  }
}
