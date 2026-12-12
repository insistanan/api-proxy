import { computed, ref, type Ref } from 'vue'
import type { AIChannelOption, GlobalAISettings } from '@/types'
import { settingsApi } from '@/api/settings'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice } from '@/features/settings/composables/types'

const empty = (): GlobalAISettings => ({ enabled: false, protocol: 'chat', channelId: '', model: '', retryOnFailure: true })

export function useGlobalAISettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const value = ref<GlobalAISettings>(empty())
  const baseline = ref(JSON.stringify(value.value))
  const channels = ref<AIChannelOption[]>([])
  const notice = ref<SettingsNotice>(null)
  const dirty = computed(() => JSON.stringify(value.value) !== baseline.value)
  const protocolChannels = computed(() => channels.value.filter(item => item.kind === value.value.protocol))
  function applySaved(settings: GlobalAISettings | undefined) {
    if (!settings) throw new Error('服务端未返回全局 AI 设置，请确认后端版本')
    value.value = { ...settings }
    baseline.value = JSON.stringify(value.value)
  }
  async function loadChannels() {
    try {
      channels.value = await settingsApi.getAIChannels()
    } catch (error) {
      notice.value = { type: 'warning', message: `读取可用 AI 渠道失败：${error instanceof Error ? error.message : String(error)}` }
    }
  }
  const save = settingsSaver(saving, reloadRequired, notice)(async () => {
    if (value.value.enabled && !value.value.channelId) throw new Error('请选择默认渠道')
    const saved = await updateSettingsSection('ai', { ...value.value }, '全局 AI')
    applySaved(saved)
    notice.value = { type: 'success', message: '全局 AI 设置已保存' }
  })
  return { value, channels, protocolChannels, dirty, notice, applySaved, loadChannels, save }
}
