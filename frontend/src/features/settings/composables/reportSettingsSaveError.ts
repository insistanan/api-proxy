import { ApiError, apiErrorText } from '@/shared/services/http'
import type { Ref } from 'vue'
import type { SettingsNotice } from '@/features/settings/composables/types'

// 保存请求已成功，返回值却缺少对应设置。按已提交处理，避免重复写入。
export function requireSavedSection<T>(value: T | null | undefined, label: string): T {
  if (!value) throw new ApiError(`服务端未返回${label}设置`, 200, undefined, 'INVALID_RESPONSE', true)
  return value
}

export function reportSettingsSaveError(error: unknown, reloadRequired: Ref<boolean>): SettingsNotice {
  if (error instanceof ApiError && error.committed) reloadRequired.value = true
  return { type: reloadRequired.value ? 'warning' : 'error', message: apiErrorText(error) }
}
