import { ref, shallowRef, type Ref } from 'vue'
import { searchApi } from '@/api/search'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { apiErrorText } from '@/shared/services/http'
import type { SearchConfig, SearchDefaults, SearchOperation } from '@/types/search'
import { settingsSaver } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice } from '@/features/settings/composables/types'

export function useSearchSettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const saved = shallowRef<SearchConfig>()
  const draft = ref<SearchDefaults>()
  const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
  const notice = ref<SettingsNotice>(null)
  const loading = ref(false)

  function apply(config: SearchConfig) {
    saved.value = config
    const { defaultSearchId, defaultReadId, maxResults, maxChars, timeoutSeconds } = config
    draft.value = { defaultSearchId, defaultReadId, maxResults, maxChars, timeoutSeconds }
    markSaved()
  }

  const request = useLatestLoad(loading)
  async function load(discardDraft = false) {
    if (!discardDraft && (loading.value || dirty.value || reloadRequired.value)) return false
    notice.value = null
    let loaded = false
    await request.run(
      searchApi.getConfig,
      config => {
        apply(config)
        loaded = true
      },
      error => {
        notice.value = { type: 'error', message: apiErrorText(error) }
      }
    )
    return loaded
  }

  function choices(operation: SearchOperation) {
    const options = (saved.value?.channels ?? [])
      .filter(channel => channel.enabled && channel.capabilities.includes(operation))
      .map(channel => ({ title: channel.name + ' · ' + channel.id, value: channel.id }))
    return [{ title: '按优先级选择', value: '' }, ...options]
  }

  const save = settingsSaver(
    saving,
    reloadRequired,
    notice
  )(
    async () => {
      if (!saved.value || !draft.value) throw new Error('请先加载联网搜索设置')
      const { maxResults, maxChars, timeoutSeconds } = draft.value
      for (const [value, limit, label] of [
        [maxResults, 100, '结果数'],
        [maxChars, 1000000, '正文字符数'],
        [timeoutSeconds, 300, '超时秒数']
      ] as const) {
        if (!Number.isInteger(value) || value < 1 || value > limit)
          throw new Error(label + '须为 1 至 ' + limit + ' 的整数')
      }
      apply(await searchApi.saveConfig({ ...saved.value, ...draft.value }))
      notice.value = { type: 'success', message: '联网搜索设置已保存' }
    },
    () => loading.value || !dirty.value
  )

  return { load, loading, save, choices, draft, notice, dirty }
}
