// settings 各分区保存失败的统一出口。
// committed=true 表示配置已落盘但收尾失败：置位 reloadRequired 锁定编辑区，
// 以 warning 提示刷新核对，不自动重试（与 useClientSettingsSave 同一提交边界约定）。
// 差异行为（如伪装开关失败回写偏好）不经过本函数，留在各自调用方。
import { ApiError, apiErrorText } from '@/shared/services/http'
import type { Ref } from 'vue'
import type { SettingsNotice } from '@/features/settings/composables/types'

export function reportSettingsSaveError(error: unknown, reloadRequired: Ref<boolean>): SettingsNotice {
  if (error instanceof ApiError && error.committed) reloadRequired.value = true
  return { type: reloadRequired.value ? 'warning' : 'error', message: apiErrorText(error) }
}
