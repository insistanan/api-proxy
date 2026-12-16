import { computed, ref } from 'vue'
import type { PiAgentProvider } from '@/types'
import { newProviderDraft, toEditableProvider, type EditableProvider } from '@/features/clients/utils/piAgentDraft'

export function usePiProviderDrafts() {
  const providers = ref<EditableProvider[]>([])
  const baselines = ref<Record<string, string>>({})
  const selectedProviderId = ref('')
  const selectedProvider = computed({
    get: () => providers.value.find(item => item.localId === selectedProviderId.value) ?? null,
    set: value => {
      if (!value) return
      const index = providers.value.findIndex(item => item.localId === value.localId)
      if (index >= 0) providers.value[index] = value
    }
  })
  const selectedBaseline = computed<EditableProvider | undefined>(() => {
    const saved = baselines.value[selectedProviderId.value]
    return saved ? JSON.parse(saved) : undefined
  })
  const dirtyProviders = computed(() =>
    providers.value.filter(provider => baselines.value[provider.localId] !== JSON.stringify(provider))
  )
  const selectedDirty = computed(
    () => !!selectedProvider.value && dirtyProviders.value.includes(selectedProvider.value)
  )
  const providerList = computed(() =>
    providers.value.map(provider => ({
      key: provider.localId,
      id: provider.id,
      title: provider.name || provider.id,
      badge: provider.apiKeyPresent
        ? { color: 'success', text: '密钥' }
        : provider.hasOAuth
          ? { color: 'info', text: 'OAuth' }
          : undefined
    }))
  )

  function loadProviders(saved: PiAgentProvider[]) {
    const previous = selectedProvider.value?.id
    providers.value = saved.map(toEditableProvider)
    baselines.value = Object.fromEntries(providers.value.map(item => [item.localId, JSON.stringify(item)]))
    const target = previous ? providers.value.find(item => item.id === previous) : undefined
    selectedProviderId.value = target?.localId ?? providers.value[0]?.localId ?? ''
  }

  function addProvider() {
    const draft = newProviderDraft()
    providers.value.push(draft)
    selectedProviderId.value = draft.localId
  }

  function removeDraft(localId: string) {
    providers.value = providers.value.filter(item => item.localId !== localId)
    delete baselines.value[localId]
    if (!selectedProvider.value) selectedProviderId.value = providers.value[0]?.localId ?? ''
  }

  function discardSelected() {
    if (!selectedDirty.value) return
    if (selectedBaseline.value) selectedProvider.value = structuredClone(selectedBaseline.value)
    else removeDraft(selectedProviderId.value)
  }

  // 先确认写入，回读成功后再用服务端规范化结果替换这一份草稿。
  function markWritten(provider: EditableProvider) {
    provider.persisted = true
    provider.id = provider.id.trim()
    baselines.value[provider.localId] = JSON.stringify(provider)
  }

  function refreshProvider(localId: string, saved: PiAgentProvider) {
    const updated = { ...toEditableProvider(saved), localId }
    providers.value = providers.value.map(item => (item.localId === localId ? updated : item))
    baselines.value[localId] = JSON.stringify(updated)
  }

  return {
    providers,
    providerList,
    dirtyProviders,
    selectedProviderId,
    selectedProvider,
    selectedBaseline,
    selectedDirty,
    loadProviders,
    addProvider,
    removeDraft,
    discardSelected,
    markWritten,
    refreshProvider
  }
}
