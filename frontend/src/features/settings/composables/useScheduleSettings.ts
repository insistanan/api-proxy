import { computed, ref, type Ref } from 'vue'
import { settingsApi } from '@/api/settings'
import type { FingerprintScheduleStatus, ScheduleConfig } from '@/types/settings'
import { ApiError } from '@/shared/services/http'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'

export function useScheduleSettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const value = ref<ScheduleConfig | null>(null)
  const status = ref<FingerprintScheduleStatus | null>(null)
  const loading = ref(false)
  const loaded = ref(false)
  const notice = ref<Notice>(null)
  const error = ref('')
  const { dirty, markSaved } = useDraftSnapshot(() => value.value)

  async function load() {
    if (loading.value || (dirty.value && !reloadRequired.value)) return
    loading.value = true
    error.value = ''
    try {
      const [schedules, fingerprintStatus] = await Promise.all([
        settingsApi.getSchedules(), settingsApi.getFingerprintScheduleStatus()
      ])
      value.value = schedules
      status.value = fingerprintStatus
      loaded.value = true
      markSaved()
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : '加载定时配置失败'
    } finally {
      loading.value = false
    }
  }

  async function refreshStatus() {
    if (!loaded.value) return
    status.value = await settingsApi.getFingerprintScheduleStatus()
    error.value = ''
  }

  async function save() {
    if (!value.value || saving.value || reloadRequired.value || !dirty.value) return
    saving.value = true
    notice.value = null
    try {
      value.value = await settingsApi.updateSchedules(value.value)
      markSaved()
      notice.value = { type: 'success', message: '定时配置已保存' }
      try {
        await refreshStatus()
      } catch (cause) {
        error.value = cause instanceof Error ? cause.message : '读取检测状态失败'
        notice.value = { type: 'warning', message: '定时配置已保存，但刷新检测状态失败。' }
      }
    } catch (cause) {
      if (cause instanceof ApiError && cause.committed) reloadRequired.value = true
      notice.value = { type: 'error', message: cause instanceof Error ? cause.message : '保存定时配置失败' }
    } finally {
      saving.value = false
    }
  }

  return { value, status, loading, loaded, notice, error, dirty: computed(() => dirty.value), load, refreshStatus, save }
}
