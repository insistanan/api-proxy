import { computed, ref, type Ref } from 'vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import type { AIChannelOption, GlobalAISettings } from '@/types'
import { settingsApi } from '@/api/settings'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice } from '@/features/settings/composables/types'

const empty = (): GlobalAISettings => ({
  enabled: false,
  protocol: 'chat',
  channelId: '',
  model: '',
  retryOnFailure: true
})

export function useGlobalAISettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const value = ref<GlobalAISettings>(empty())
  const { dirty, markSaved } = useDraftSnapshot(() => value.value)
  markSaved()
  const loading = ref(false)
  const channelError = ref('')
  const channels = ref<AIChannelOption[]>([])
  const notice = ref<SettingsNotice>(null)
  const protocolChannels = computed(() => channels.value.filter(item => item.kind === value.value.protocol))
  function applySaved(settings: GlobalAISettings | undefined) {
    if (!settings) throw new Error('服务端未返回全局 AI 设置，请确认后端版本')
    value.value = { ...settings }
    markSaved()
  }
  async function loadChannels() {
    if (loading.value) return
    channelError.value = ''
    return runWithBusy(
      loading,
      async () => {
        channels.value = await settingsApi.getAIChannels()
      },
      error => {
        channelError.value = `读取可用 AI 渠道失败：${error instanceof Error ? error.message : String(error)}`
      }
    )
  }
  const save = settingsSaver(
    saving,
    reloadRequired,
    notice
  )(async () => {
    if (value.value.enabled && (loading.value || channelError.value)) throw new Error('请先读取可用渠道')
    if (value.value.enabled && !protocolChannels.value.some(item => item.id === value.value.channelId))
      throw new Error('请选择可用的默认渠道')
    const saved = await updateSettingsSection('ai', { ...value.value }, '全局 AI')
    applySaved(saved)
    notice.value = { type: 'success', message: '全局 AI 设置已保存' }
  })
  return { value, loading, channelError, channels, protocolChannels, dirty, notice, applySaved, loadChannels, save }
}
