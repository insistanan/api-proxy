import { apiErrorText } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { computed, reactive, ref, watch, type Ref } from 'vue'
import { settingsApi } from '@/api/settings'
import { API_TAB_LABELS, clientIdentityLabel } from '@/types'
import type { ClientDisguiseIdentity, ClientDisguiseProtocol, ClientDisguiseStatus, DisguiseSettings } from '@/types'
import type { SettingsNotice as Notice, SettingsSection } from '@/features/settings/composables/types'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'

const disguiseVersionRule = (value: string) => {
  const version = value.trim()
  return (
    !version ||
    (version.length <= 64 &&
      /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$/.test(
        version
      )) ||
    '请输入版本号，例如 2.1.238 或 0.150.1-beta.1'
  )
}
const formatSyncTime = (timestamp?: number) => formatDateTimeOr(timestamp, '尚未成功查询')

export function useDisguiseSettings(
  saving: Ref<boolean>,
  reloadRequired: Ref<boolean>,
  activeSection: Ref<SettingsSection>
) {
  const disguiseFormRef = ref()
  const versions = reactive({ claudeCodeVersion: '', codexVersion: '', antigravityVersion: '', opencodeVersion: '' })
  // 指纹规则在表单里以多行文本编辑（每行一条正则），保存时才拆分为数组。
  const identityPatternsText = ref('')
  const disguiseAutoUpdate = ref(true)
  const disguiseNotice = ref<Notice>(null)
  const disguiseInfo = ref<ClientDisguiseStatus | null>(null)
  const disguiseStatusError = ref('')
  const disguiseChecking = ref(false)

  const disguiseDraft = computed<DisguiseSettings>(() => ({
    claudeCodeVersion: versions.claudeCodeVersion.trim(),
    codexVersion: versions.codexVersion.trim(),
    antigravityVersion: versions.antigravityVersion.trim(),
    opencodeVersion: versions.opencodeVersion.trim(),
    autoUpdateFromRegistry: disguiseAutoUpdate.value,
    identityPatterns: identityPatternsText.value
      .split(/\r?\n/)
      .map(line => line.trim())
      .filter(line => line.length > 0)
  }))

  const { dirty: disguiseDirty, markSaved } = useDraftSnapshot(() => disguiseDraft.value)

  const disguiseToggleLoading = ref<ClientDisguiseProtocol | null>(null)

  const statusRequest = useLatestLoad()
  async function loadDisguiseStatus() {
    let loaded = false
    await statusRequest.run(
      settingsApi.getClientDisguise,
      info => {
        disguiseInfo.value = info
        disguiseStatusError.value = ''
        loaded = true
      },
      error => {
        disguiseInfo.value = null
        disguiseStatusError.value = apiErrorText(error, '读取伪装状态失败')
      }
    )
    return loaded
  }

  const save = settingsSaver(saving, reloadRequired, disguiseNotice)
  function setClientDisguiseIdentity(protocol: ClientDisguiseProtocol, identity: ClientDisguiseIdentity) {
    const info = disguiseInfo.value
    if (!info || protocol === 'gemini' || info.identitiesByProtocol[protocol] === identity) return
    return save(async () => {
      disguiseToggleLoading.value = protocol
      statusRequest.invalidate()
      try {
        await settingsApi.setClientDisguise(protocol, identity)
        info.identitiesByProtocol[protocol] = identity
        disguiseNotice.value = {
          type: 'success',
          message: `${API_TAB_LABELS[protocol]} 伪装已设置为 ${clientIdentityLabel(identity)}`
        }
      } finally {
        disguiseToggleLoading.value = null
      }
    })()
  }

  const refreshDisguiseVersions = async () => {
    if (disguiseChecking.value || saving.value || reloadRequired.value) return
    disguiseChecking.value = true
    disguiseStatusError.value = ''
    try {
      const result = await settingsApi.refreshClientDisguise()
      if (!result?.queued) throw new Error('未能确认版本查询是否已排队')
      if (saving.value || reloadRequired.value) return
      disguiseNotice.value = { type: 'success', message: '版本查询已排队，结果会自动刷新' }
      await loadDisguiseStatus()
    } catch (error) {
      disguiseStatusError.value = error instanceof Error ? error.message : '请求版本查询失败'
    } finally {
      disguiseChecking.value = false
    }
  }

  watch(
    activeSection,
    (section, _, onCleanup) => {
      if (section !== 'disguise') return
      const refresh = () => {
        if (!statusRequest.inFlight() && !saving.value && !reloadRequired.value) void loadDisguiseStatus()
      }
      refresh()
      const timer = setInterval(refresh, 5000)
      onCleanup(() => clearInterval(timer))
    },
    { immediate: true }
  )

  function applySaved(saved: DisguiseSettings) {
    versions.claudeCodeVersion = saved.claudeCodeVersion
    versions.codexVersion = saved.codexVersion
    versions.antigravityVersion = saved.antigravityVersion
    versions.opencodeVersion = saved.opencodeVersion
    identityPatternsText.value = (saved.identityPatterns ?? []).join('\n')
    disguiseAutoUpdate.value = saved.autoUpdateFromRegistry
    markSaved()
  }

  const saveDisguiseSettings = save(async () => {
    const { valid } = await disguiseFormRef.value.validate()
    if (!valid) return
    applySaved(await updateSettingsSection('disguise', disguiseDraft.value, '伪装'))
    disguiseNotice.value = { type: 'success', message: '客户端伪装设置已保存' }
    await loadDisguiseStatus()
  })

  return {
    applySaved,
    versions,
    identityPatternsText,
    disguiseFormRef,
    disguiseAutoUpdate,
    disguiseToggleLoading,
    setClientDisguiseIdentity,
    disguiseNotice,
    disguiseInfo,
    disguiseStatusError,
    disguiseChecking,
    disguiseVersionRule,
    formatSyncTime,
    disguiseDirty,
    loadDisguiseStatus,
    refreshDisguiseVersions,
    saveDisguiseSettings,
    saving
  }
}
