import { computed, ref, type Ref } from 'vue'
import { settingsApi } from '@/api/settings'
import { builtinSkillSettingsApi as api } from '@/api/builtinSkillSettings'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import type {
  AvailableSource,
  BuiltinSkillId,
  BuiltinSkillSettings,
  LocalConnection
} from '@/types/builtinSkillSettings'
import { settingsSaver } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice } from '@/features/settings/composables/types'

function validateBuiltinDraft(id: BuiltinSkillId, data: BuiltinSkillSettings) {
  if (id !== 'generate-image') return
  if (!data.model.trim()) throw new Error('请选择或填写默认图片模型')
  if (data.size && !/^(auto|[124]K|[1-9]\d*[xX×][1-9]\d*)$/i.test(data.size)) {
    throw new Error('请输入有效尺寸，例如 1024x1024')
  }
  if (data.format === 'svg' && data.count !== 1) throw new Error('SVG 仅支持单张输出')
}

function requireProfile(data: BuiltinSkillSettings, saved: boolean) {
  if (
    !data?.revision ||
    !data.url ||
    typeof data.local !== 'boolean' ||
    typeof data.hasKey !== 'boolean' ||
    !data.model ||
    !data.mode ||
    !Array.isArray(data.channels) ||
    typeof data.saveSources !== 'boolean' ||
    [data.count, data.limit, data.searches, data.reads, data.seconds].some(
      value => !Number.isInteger(value) || value < 1
    ) ||
    [
      data.key,
      data.size,
      data.quality,
      data.format,
      data.download_proxy,
      data.language,
      data.searchId,
      data.readId,
      data.saveDir
    ].some(value => typeof value !== 'string')
  ) {
    throw new ApiError('未收到完整的技能设置，请重新读取后核对', 200, undefined, 'INVALID_RESPONSE', saved)
  }
}

function requireLocalConnection(data: LocalConnection) {
  if (
    !data?.url ||
    !data.defaultImageModel ||
    typeof data.hasKey !== 'boolean' ||
    typeof data.researchDir !== 'string' ||
    !Array.isArray(data.models) ||
    data.models.some(model => typeof model !== 'string' || !model.trim())
  ) {
    throw new Error('未收到完整的本机连接设置，请重新读取。')
  }
}

function useImageSuggestions() {
  const names = ref<string[]>([])
  const loading = ref(false)
  const error = ref('')
  const request = useLatestLoad(loading)
  function load() {
    error.value = ''
    return request.run(
      signal => settingsApi.getModelSuggestions(signal),
      entries => {
        names.value = entries.filter(entry => entry.protocols.includes('images')).map(entry => entry.name)
      },
      cause => {
        names.value = []
        error.value = apiErrorText(cause)
      }
    )
  }
  return { names, loading, error, load }
}

export function useBuiltinSkillSettings(
  id: BuiltinSkillId,
  saving: Ref<boolean>,
  reloadRequired: Ref<boolean>,
  onSaved: (saved: BuiltinSkillSettings, unchangedConnectionRevision?: string) => void
) {
  const draft = ref<BuiltinSkillSettings>()
  const local = ref<LocalConnection>()
  const notice = ref<SettingsNotice>(null)
  const loading = ref(false)
  const checking = ref(false)
  const profiles = useLatestLoad(loading)
  const checks = useLatestLoad(checking)
  const suggestions = useImageSuggestions()
  const gatewayModels = ref<string[]>([])
  const models = computed(() => [...new Set([...suggestions.names.value, ...gatewayModels.value])])
  const sources = ref<AvailableSource[]>()
  // 修订号由两个表单共享，推进修订不属于用户改动。
  const { dirty, markSaved } = useDraftSnapshot(() => ({ ...draft.value, revision: undefined }))

  let baseline: BuiltinSkillSettings | undefined
  function apply(data: BuiltinSkillSettings) {
    baseline = data
    draft.value = { ...data, channels: [...data.channels] }
    markSaved()
  }

  function resetConnection(models: string[]) {
    checks.invalidate()
    gatewayModels.value = models
    sources.value = undefined
    notice.value = null
  }

  async function load(discardDraft = false) {
    if (!discardDraft && (loading.value || checking.value || dirty.value || reloadRequired.value)) return false
    checks.invalidate()
    notice.value = null
    let loaded = false
    const profile = profiles.run(
      signal => Promise.all([api.defaults(signal), api.get(id, signal)]),
      async ([defaults, data]) => {
        requireProfile(data, false)
        requireLocalConnection(defaults)
        local.value = defaults
        resetConnection(data.local ? defaults.models : [])
        apply(data)
        loaded = true
        if (id === 'web-research' && data.local && data.hasKey) await check()
      },
      cause => {
        notice.value = { type: 'error', message: apiErrorText(cause) }
      }
    )
    await Promise.all([profile, id === 'generate-image' && suggestions.load()])
    return loaded
  }

  function changeConnection(useLocal: boolean, url = '') {
    const current = draft.value
    const defaults = local.value
    if (!current || !defaults) return
    const address = useLocal ? defaults.url : url
    if (current.local === useLocal && current.url === address) return
    current.local = useLocal
    current.url = address
    current.key = ''
    current.hasKey = useLocal && defaults.hasKey
    if (id === 'generate-image') {
      current.model = defaults.defaultImageModel
    } else {
      current.channels = []
      current.searchId = ''
      current.readId = ''
      if (useLocal && !current.saveDir.trim() && defaults.researchDir) current.saveDir = defaults.researchDir
    }
    resetConnection(useLocal ? defaults.models : [])
  }

  function check() {
    const current = draft.value
    if (!current || checking.value) return
    return checks.run(
      signal => api.check(id, current, signal),
      result => {
        if (id === 'web-research') {
          if (!Array.isArray(result.channels)) throw new Error('未返回可用的搜索渠道清单')
          sources.value = result.channels
        } else {
          if (!Array.isArray(result.models)) throw new Error('未返回可用的图片模型清单')
          gatewayModels.value = result.models
        }
        notice.value = { type: 'success', message: '已连接网关' }
      },
      cause => {
        sources.value = undefined
        gatewayModels.value = []
        notice.value = { type: 'error', message: apiErrorText(cause) }
      }
    )
  }

  const save = settingsSaver(
    saving,
    reloadRequired,
    notice
  )(
    async () => {
      const data = draft.value!
      validateBuiltinDraft(id, data)
      const saved = await api.save(id, data)
      requireProfile(saved, true)
      const unchanged = !data.key && baseline?.local === saved.local && baseline.url === saved.url
      apply(saved)
      onSaved(saved, unchanged ? data.revision : undefined)
      notice.value = { type: 'success', message: '技能设置已保存' }
    },
    () => loading.value || checking.value || !dirty.value
  )

  function syncSharedConnection(source: BuiltinSkillSettings, unchangedConnectionRevision?: string) {
    const current = draft.value
    const defaults = local.value
    if (!current || !defaults) {
      if (loading.value) void load(true)
      return
    }
    profiles.invalidate()
    checks.invalidate()
    const sameConnection =
      current.revision === unchangedConnectionRevision && current.local === source.local && current.url === source.url
    if (dirty.value) {
      if (sameConnection && !current.key) current.revision = source.revision
      else notice.value = { type: 'warning', message: '共享连接或配置已变化，请核对草稿并重新读取。' }
      return
    }
    if (!sameConnection) resetConnection(source.local ? defaults.models : [])
    apply(source)
  }

  return {
    id,
    draft,
    local,
    models,
    suggestionsLoading: suggestions.loading,
    suggestionsError: suggestions.error,
    sources,
    dirty,
    notice,
    loading,
    checking,
    load,
    save,
    changeConnection,
    check,
    syncSharedConnection
  }
}
