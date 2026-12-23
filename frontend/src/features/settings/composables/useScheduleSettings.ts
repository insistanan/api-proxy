import { ref, type Ref } from 'vue'
import { settingsApi } from '@/api/settings'
import type { FingerprintScheduleStatus, ScheduleConfig } from '@/types/settings'
import { settingsSaver } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { ApiError, apiErrorText } from '@/shared/services/http'

function requireSchedule(data: ScheduleConfig, saved: boolean) {
  if (
    !Array.isArray(data?.fingerprint?.protocols) ||
    !Array.isArray(data.cacheKeepalives) ||
    typeof data.chatEnabled !== 'boolean' ||
    typeof data.chatTimedSpeech !== 'boolean' ||
    typeof data.reviewAutoEnabled !== 'boolean' ||
    typeof data.fingerprint.enabled !== 'boolean' ||
    typeof data.chatAwaySpeech !== 'boolean' ||
    !Number.isInteger(data.chatJitterPercent) ||
    !Number.isInteger(data.chatIntervalMinutes) ||
    !Number.isInteger(data.fingerprint.intervalMinutes) ||
    !Number.isInteger(data.fingerprint.topN) ||
    data.cacheKeepalives.some(
      item => !item?.channelId || typeof item.enabled !== 'boolean' || typeof item.paused !== 'boolean'
    )
  ) {
    throw new ApiError('未收到完整的定时配置，请重新加载核对。', 200, undefined, 'INVALID_RESPONSE', saved)
  }
  return data
}

export function useScheduleSettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const value = ref<ScheduleConfig | null>(null)
  const status = ref<FingerprintScheduleStatus | null>(null)
  const loading = ref(false)
  const loaded = ref(false)
  const notice = ref<Notice>(null)
  const error = ref('')
  const { dirty, markSaved } = useDraftSnapshot(() => value.value)

  const settingsRequest = useLatestLoad(loading)
  const statusRequest = useLatestLoad()
  async function load(discardDraft = false) {
    if (!discardDraft && (loading.value || dirty.value || reloadRequired.value)) return false
    statusRequest.invalidate()
    error.value = ''
    notice.value = null
    let applied = false
    await settingsRequest.run(
      signal => Promise.all([settingsApi.getSchedules(signal), settingsApi.getFingerprintScheduleStatus(signal)]),
      ([schedules, fingerprintStatus]) => {
        value.value = requireSchedule(schedules, false)
        status.value = fingerprintStatus
        loaded.value = true
        markSaved()
        applied = true
      },
      cause => {
        error.value = apiErrorText(cause, '加载定时配置失败')
      }
    )
    return applied
  }

  function refreshStatus(afterSave = false) {
    if (!loaded.value || loading.value || reloadRequired.value || (saving.value && !afterSave)) return
    return statusRequest.run(
      signal => settingsApi.getFingerprintScheduleStatus(signal),
      result => {
        status.value = result
        error.value = ''
      },
      cause => {
        error.value = apiErrorText(cause, '读取检测状态失败')
        if (afterSave) notice.value = { type: 'warning', message: '定时配置已保存，但刷新检测状态失败。' }
      }
    )
  }

  const save = settingsSaver(saving, reloadRequired, notice, {
    committedType: 'error',
    unknownErrorText: '保存定时配置失败'
  })(
    async () => {
      statusRequest.invalidate()
      value.value = requireSchedule(await settingsApi.updateSchedules(value.value!), true)
      markSaved()
      notice.value = { type: 'success', message: '定时配置已保存' }
      await refreshStatus(true)
    },
    () => loading.value || !value.value || !dirty.value
  )

  return {
    value,
    status,
    loading,
    loaded,
    notice,
    error,
    dirty,
    load,
    refreshStatus,
    save
  }
}
