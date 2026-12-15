import { computed, ref, type Ref } from 'vue'
import { settingsApi } from '@/api/settings'
import { apiErrorText } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import { officialSettingsApi as api } from '@/api/officialSettings'
import type { AvailableSource, LocalConnection, OfficialId, OfficialSettings } from '@/types/officialSettings'
import { settingsSaver } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice } from '@/features/settings/composables/types'

export function useOfficialSettings(id: OfficialId, saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const draft = ref<OfficialSettings>()
  const local = ref<LocalConnection>()
  const notice = ref<SettingsNotice>(null)
  const loading = ref(false)
  const checking = ref(false)
  const gatewayModels = ref<string[]>([])
  const suggestedModels = ref<string[]>([])
  const suggestionsLoading = ref(false)
  const suggestionsError = ref('')
  const suggestions = useLatestLoad(suggestionsLoading)
  const models = computed(() => [...new Set([...suggestedModels.value, ...gatewayModels.value])])
  const sources = ref<AvailableSource[]>()
  const { dirty, markSaved } = useDraftSnapshot(() => draft.value)

  function apply(data: OfficialSettings) {
    draft.value = data
    markSaved()
  }

  async function load() {
    if (id !== 'generate-image') return loadProfile()
    suggestionsError.value = ''
    await Promise.all([
      loadProfile(),
      suggestions.run(
        signal => settingsApi.getModelSuggestions(signal),
        entries => {
          suggestedModels.value = entries.filter(entry => entry.protocols.includes('images')).map(entry => entry.name)
        },
        cause => {
          suggestedModels.value = []
          suggestionsError.value = apiErrorText(cause)
        }
      )
    ])
  }

  async function loadProfile() {
    if (loading.value || (dirty.value && !reloadRequired.value)) return
    notice.value = null
    return runWithBusy(
      loading,
      async () => {
        const [defaults, data] = await Promise.all([api.defaults(), api.get(id)])
        local.value = defaults
        sources.value = undefined
        gatewayModels.value = data.local ? defaults.models : []
        apply(data)
        if (id === 'web-research' && data.local && data.hasKey) await check()
      },
      cause => {
        notice.value = { type: 'error', message: apiErrorText(cause) }
        draft.value = undefined
        markSaved()
      }
    )
  }

  function changeConnection(useLocal: boolean, url = '') {
    const current = draft.value!
    const defaults = local.value!
    const changed = useLocal !== current.local || url !== current.url
    if (!changed) return
    current.local = useLocal
    current.url = useLocal ? defaults.url : url
    current.key = ''
    current.hasKey = useLocal && defaults.hasKey
    current.channels = []
    current.searchId = ''
    current.readId = ''
    if (id === 'generate-image') current.model = defaults.defaultImageModel
    if (id === 'web-research' && useLocal && !current.saveDir?.trim() && defaults.researchDir) {
      current.saveDir = defaults.researchDir
    }
    gatewayModels.value = useLocal ? defaults.models : []
    sources.value = undefined
    notice.value = null
  }

  async function check() {
    if (!draft.value || checking.value) return
    checking.value = true
    try {
      const result = await api.check(id, draft.value)
      if (id === 'web-research') {
        if (!Array.isArray(result.channels)) throw new Error('未返回可用的搜索渠道清单')
        sources.value = result.channels
      } else {
        if (!Array.isArray(result.models)) throw new Error('未返回可用的图片模型清单')
        gatewayModels.value = result.models
      }
      notice.value = { type: 'success', message: '已连接网关' }
    } catch (cause) {
      sources.value = undefined
      gatewayModels.value = []
      notice.value = { type: 'error', message: apiErrorText(cause) }
    } finally {
      checking.value = false
    }
  }

  const save = settingsSaver(
    saving,
    reloadRequired,
    notice
  )(
    async () => {
      const data = draft.value!
      if (id === 'generate-image') {
        if (!data.model.trim()) throw new Error('请选择或填写默认图片模型')
        if (data.size && !/^(auto|[124]K|[1-9]\d*[xX×][1-9]\d*)$/i.test(data.size))
          throw new Error('请输入有效尺寸，例如 1024x1024')
        if (data.format === 'svg' && data.count !== 1) throw new Error('SVG 仅支持单张输出')
      }
      apply(await api.save(id, data))
      notice.value = { type: 'success', message: '技能设置已保存' }
    },
    () => loading.value || checking.value || !dirty.value
  )

  return {
    id,
    draft,
    local,
    models,
    suggestionsLoading,
    suggestionsError,
    sources,
    dirty,
    notice,
    loading,
    checking,
    load,
    save,
    changeConnection,
    check
  }
}
