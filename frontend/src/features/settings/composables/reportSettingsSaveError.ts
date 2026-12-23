import { runWithBusy } from '@/shared/composables/runWithBusy'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { requiresSettingsReload, settingsApi } from '@/api/settings'
import type { AppSettings } from '@/types'
import type { Ref } from 'vue'
import type { SettingsNotice } from '@/features/settings/composables/types'

export async function updateSettingsSection<K extends keyof AppSettings>(
  key: K,
  value: NonNullable<AppSettings[K]>,
  label: string
) {
  const saved = (await settingsApi.updateSettings({ [key]: value }))?.[key]
  // 已通过提交点，缺少返回值时必须先重读，避免用户重复写入。
  if (!saved) throw new ApiError(`服务端未返回${label}设置`, 200, undefined, 'INVALID_RESPONSE', true)
  return saved
}

export function settingsSaver(
  saving: Ref<boolean>,
  reloadRequired: Ref<boolean>,
  notice: Ref<SettingsNotice>,
  options: { committedType?: 'warning' | 'error'; unknownErrorText?: string } = {}
) {
  return (submit: () => Promise<void>, blocked?: () => boolean) => async () => {
    if (saving.value || reloadRequired.value || blocked?.()) return
    notice.value = null
    return runWithBusy(saving, submit, error => {
      if (requiresSettingsReload(error) || (error instanceof ApiError && error.status === 409))
        reloadRequired.value = true
      notice.value = {
        type: reloadRequired.value ? (options.committedType ?? 'warning') : 'error',
        message: apiErrorText(error, options.unknownErrorText)
      }
    })
  }
}
