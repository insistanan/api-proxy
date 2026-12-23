import { computed, ref, type Ref } from 'vue'
import type { ModelSuggestion } from '@/types'
import { settingsApi } from '@/api/settings'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { apiErrorText } from '@/shared/services/http'
import { settingsSaver } from '@/features/settings/composables/reportSettingsSaveError'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import type { SettingsNotice } from '@/features/settings/composables/types'

export function useModelSuggestions(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const entries = ref<ModelSuggestion[]>([])
  const newNames = ref('')
  const loaded = ref(false)
  const loading = ref(false)
  const notice = ref<SettingsNotice>(null)
  const snapshot = useDraftSnapshot(() => entries.value)
  const hasNewNames = computed(() => !!newNames.value.trim())
  const dirty = computed(() => hasNewNames.value || snapshot.dirty.value)

  const applySaved = (saved: ModelSuggestion[]) => {
    entries.value = saved.map(entry => ({ name: entry.name, protocols: [...entry.protocols] }))
    snapshot.markSaved()
  }

  const request = useLatestLoad(loading)
  async function load(discardDraft = false) {
    if (!discardDraft && (loading.value || loaded.value || reloadRequired.value)) return false
    notice.value = null
    let applied = false
    await request.run(
      settingsApi.getModelSuggestions,
      saved => {
        applySaved(saved)
        newNames.value = ''
        loaded.value = true
        applied = true
      },
      error => {
        notice.value = { type: 'error', message: apiErrorText(error) }
      }
    )
    return applied
  }

  function addModels() {
    const names = newNames.value
      .split(/\r?\n/)
      .map(name => name.trim())
      .filter(Boolean)
    const known = new Set(entries.value.map(entry => entry.name))
    const additions: ModelSuggestion[] = []
    for (const name of names) {
      if (name === '*' || known.has(name)) {
        notice.value = {
          type: 'error',
          message: name === '*' ? '* 由模型映射提供，无需加入建议' : `模型「${name}」已在列表中`
        }
        return
      }
      known.add(name)
      additions.push({ name, protocols: [] })
    }
    entries.value.unshift(...additions)
    newNames.value = ''
    notice.value = null
  }

  function removeModel(name: string) {
    entries.value = entries.value.filter(entry => entry.name !== name)
    notice.value = null
  }

  const save = settingsSaver(
    saving,
    reloadRequired,
    notice
  )(
    async () => {
      applySaved(await settingsApi.saveModelSuggestions(entries.value))
      notice.value = { type: 'success', message: '模型建议已保存，重新打开渠道编辑页或内置 Skill 设置时生效。' }
    },
    () => loading.value || !loaded.value || hasNewNames.value || !snapshot.dirty.value
  )

  return { entries, newNames, loaded, loading, saving, notice, hasNewNames, dirty, load, addModels, removeModel, save }
}
