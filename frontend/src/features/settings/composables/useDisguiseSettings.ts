import { ApiError, apiErrorText } from '@/shared/services/http'
import { computed, onUnmounted, reactive, ref, toRefs, watch, type Ref } from 'vue'
import { settingsApi } from '@/api/settings'
import { usePreferencesStore } from '@/shared/stores/preferences'
import {
  CLIENT_DISGUISE_PROTOCOLS as DISGUISE_PROTOCOLS,
  CLIENT_DISGUISE_PROTOCOL_LABELS as DISGUISE_PROTOCOL_LABELS,
  clientIdentityLabel
} from '@/types'
import type { ClientDisguiseIdentity, ClientDisguiseProtocol, ClientDisguiseStatus, DisguiseSettings } from '@/types'
import type { SettingsNotice as Notice, SettingsSection } from '@/features/settings/composables/types'
import { reportSettingsSaveError, requireSavedSection } from '@/features/settings/composables/reportSettingsSaveError'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'

const disguiseVersionRule = (value: string) => {
  const version = value.trim()
  return !version || (version.length <= 64 && /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$/.test(version)) || '请输入版本号，例如 2.1.238 或 0.150.1-beta.1'
}
const formatSyncTime = (timestamp?: number) => formatDateTimeOr(timestamp, '尚未成功查询')

// 仅在指定设置页刷新后台状态，离开页面或卸载时释放定时器。须在 setup 中同步调用。
function pollWhileActive(activeSection: Ref<SettingsSection>, section: SettingsSection, load: () => Promise<void>) {
  let timer: ReturnType<typeof setInterval> | undefined
  watch(activeSection, current => {
    if (timer) clearInterval(timer)
    timer = undefined
    if (current === section) {
      void load()
      timer = setInterval(() => { void load() }, 5000)
    }
  }, { immediate: true })
  onUnmounted(() => {
    if (timer) clearInterval(timer)
  })
}

// 把后端返回的伪装身份镜像到 preferences store，保持设置页与渠道页顶部快捷开关同步。
function syncDisguisePreferences(
  preferencesStore: ReturnType<typeof usePreferencesStore>,
  info: ClientDisguiseStatus
) {
  const identities = info.identitiesByProtocol
  if (identities) {
    for (const protocol of DISGUISE_PROTOCOLS) {
      preferencesStore.setClientDisguise(protocol, identities[protocol] ?? 'off')
    }
    return
  }
  // 兼容尚未升级的后端：只有 Messages / Responses 有状态。
  preferencesStore.setClientDisguise('messages', info.claudeCodeDisguiseEnabled ? 'claude-code' : 'off')
  preferencesStore.setClientDisguise('responses', info.codexDisguiseEnabled ? 'codex' : 'off')
}

export function useDisguiseSettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>, activeSection: Ref<SettingsSection>) {
  // 全局伪装开关与渠道页顶部快捷开关共用同一 Pinia 状态，任一处切换后另一处即时同步。
  const preferencesStore = usePreferencesStore()
  const disguiseFormRef = ref()
  const versions = reactive({ claudeCodeVersion: '', codexVersion: '', antigravityVersion: '', opencodeVersion: '' })
  const { claudeCodeVersion: disguiseClaudeVersion, codexVersion: disguiseCodexVersion } = toRefs(versions)
  // 指纹规则在表单里以多行文本编辑（每行一条正则），保存时才拆分为数组。
  const identityPatternsText = ref('')
  const disguiseAutoUpdate = ref(true)
  const disguiseNotice = ref<Notice>(null)
  const disguiseInfo = ref<ClientDisguiseStatus | null>(null)
  const disguiseStatusError = ref('')
  const disguiseChecking = ref(false)

  const disguiseDraft = computed<DisguiseSettings>(() => ({
    claudeCodeVersion: disguiseClaudeVersion.value.trim(),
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

  // 开关本体持久化在服务端配置中，这里只镜像到 preferences store 供两个页面共同渲染。
  const claudeCodeDisguiseEnabled = computed(() => preferencesStore.claudeCodeDisguiseEnabled)
  const codexDisguiseEnabled = computed(() => preferencesStore.codexDisguiseEnabled)
  const disguiseToggleLoading = ref<ClientDisguiseProtocol | null>(null)

  const loadDisguiseStatus = async () => {
    try {
      const info = await settingsApi.getClientDisguise()
      disguiseInfo.value = info
      syncDisguisePreferences(preferencesStore, info)
      disguiseStatusError.value = ''
    } catch (error) {
      disguiseInfo.value = null
      disguiseStatusError.value = error instanceof Error ? error.message : '读取伪装状态失败'
    }
  }

  // 设置页下拉与渠道页顶部快捷菜单调用同一接口，保证两条入口没有独立状态。
  const setClientDisguiseIdentity = async (protocol: ClientDisguiseProtocol, identity: ClientDisguiseIdentity) => {
    if (disguiseToggleLoading.value || saving.value || reloadRequired.value) return
    const previous = preferencesStore.clientDisguiseByProtocol[protocol] ?? 'off'
    if (previous === identity) return
    disguiseNotice.value = null
    disguiseToggleLoading.value = protocol
    try {
      await settingsApi.setClientDisguise(protocol, identity)
      preferencesStore.setClientDisguise(protocol, identity)
      if (disguiseInfo.value?.identitiesByProtocol) {
        disguiseInfo.value.identitiesByProtocol[protocol] = identity
      }
      disguiseNotice.value = {
        type: 'success',
        message: `${DISGUISE_PROTOCOL_LABELS[protocol]} 伪装已设置为 ${clientIdentityLabel(identity)}`
      }
    } catch (error) {
      if (error instanceof ApiError && error.committed) {
        reloadRequired.value = true
        disguiseNotice.value = { type: 'warning', message: apiErrorText(error) }
        return
      }
      // 保存失败时回写切换前的状态，避免按钮与服务端实际配置不一致。
      preferencesStore.setClientDisguise(protocol, previous)
      disguiseNotice.value = {
        type: 'error',
        message: error instanceof Error ? error.message : '切换客户端伪装失败'
      }
    } finally {
      disguiseToggleLoading.value = null
    }
  }

  const refreshDisguiseVersions = async () => {
    disguiseChecking.value = true
    disguiseStatusError.value = ''
    try {
      await settingsApi.refreshClientDisguise()
      disguiseNotice.value = { type: 'success', message: '版本查询已排队，结果会自动刷新' }
      await loadDisguiseStatus()
    } catch (error) {
      disguiseStatusError.value = error instanceof Error ? error.message : '请求版本查询失败'
    } finally {
      disguiseChecking.value = false
    }
  }

  pollWhileActive(activeSection, 'disguise', loadDisguiseStatus)

  const identities = computed<Record<ClientDisguiseProtocol, ClientDisguiseIdentity>>(() => ({
    messages: preferencesStore.clientDisguiseByProtocol.messages ?? 'off',
    responses: preferencesStore.clientDisguiseByProtocol.responses ?? 'off',
    chat: preferencesStore.clientDisguiseByProtocol.chat ?? 'off',
    gemini: preferencesStore.clientDisguiseByProtocol.gemini ?? 'off'
  }))

  function applySaved(saved: DisguiseSettings) {
    disguiseClaudeVersion.value = saved.claudeCodeVersion
    disguiseCodexVersion.value = saved.codexVersion
    versions.antigravityVersion = saved.antigravityVersion ?? ''
    versions.opencodeVersion = saved.opencodeVersion ?? ''
    identityPatternsText.value = (saved.identityPatterns ?? []).join('\n')
    disguiseAutoUpdate.value = saved.autoUpdateFromRegistry
    markSaved()
  }

  const saveDisguiseSettings = async () => {
    if (saving.value || reloadRequired.value) return
    disguiseNotice.value = null
    saving.value = true
    try {
      const { valid } = await disguiseFormRef.value.validate()
      if (!valid) return
      const settings = await settingsApi.updateSettings({ disguise: disguiseDraft.value })
      applySaved(requireSavedSection(settings.disguise, '伪装'))
      disguiseNotice.value = { type: 'success', message: '客户端伪装设置已保存' }
      await loadDisguiseStatus()
    } catch (error) {
      disguiseNotice.value = reportSettingsSaveError(error, reloadRequired)
    } finally {
      saving.value = false
    }
  }

  return {
    applySaved,
    versions,
    identityPatternsText,
    disguiseFormRef,
    disguiseClaudeVersion,
    disguiseCodexVersion,
    disguiseAutoUpdate,
    claudeCodeDisguiseEnabled,
    codexDisguiseEnabled,
    identities,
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
