import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import { channelsApi } from '@/api/channels'
import type { ConversationProtocol } from '@/features/channels'
import { apiErrorText } from '@/shared/services/http'
import {
  filterDirectChannels,
  type DirectChannelOption,
  type DirectChannelSelection
} from '@/features/clients/utils/directChannel'

export function useDirectChannelPick(
  protocol: Ref<ConversationProtocol | null>,
  enabled: Ref<boolean>,
  resetKey: Ref<string | undefined>,
  onSelect: (selection: DirectChannelSelection) => void
) {
  const channels = ref<DirectChannelOption[]>([])
  const loading = ref(false)
  const loadError = ref('')
  const selectedChannelId = ref<string | null>(null)
  const selectedBaseUrl = ref('')
  const selectedApiKey = ref('')
  let requestRevision = 0
  let disposed = false

  const selectedChannel = computed(
    () => channels.value.find(item => item.id === selectedChannelId.value) ?? null
  )

  function clearSelection() {
    selectedChannelId.value = null
    selectedBaseUrl.value = ''
    selectedApiKey.value = ''
  }

  async function loadChannels() {
    const currentProtocol = protocol.value
    const current = ++requestRevision
    if (!enabled.value || !currentProtocol) {
      channels.value = []
      loading.value = false
      loadError.value = ''
      return
    }
    loading.value = true
    loadError.value = ''
    try {
      const dashboard = await channelsApi.getChannelDashboard(currentProtocol)
      if (disposed || requestRevision !== current) return
      channels.value = filterDirectChannels(dashboard, currentProtocol)
      if (selectedChannelId.value && !channels.value.some(item => item.id === selectedChannelId.value)) {
        clearSelection()
      }
    } catch (error) {
      if (disposed || requestRevision !== current) return
      channels.value = []
      loadError.value = apiErrorText(error)
    } finally {
      if (requestRevision === current) loading.value = false
    }
  }

  function emitCurrentSelection() {
    const currentProtocol = protocol.value
    const channel = selectedChannel.value
    if (!currentProtocol || !channel || !selectedBaseUrl.value || !selectedApiKey.value) return
    onSelect({
      protocol: currentProtocol,
      channel,
      baseUrl: selectedBaseUrl.value,
      apiKey: selectedApiKey.value
    })
  }

  function selectChannel(channelId: string | null) {
    selectedChannelId.value = channelId
    const channel = channels.value.find(item => item.id === channelId) ?? null
    if (!channel) {
      selectedBaseUrl.value = ''
      selectedApiKey.value = ''
      return
    }
    selectedBaseUrl.value = channel.baseUrls[0] ?? ''
    selectedApiKey.value = channel.apiKeys[0] ?? ''
    emitCurrentSelection()
  }

  function selectBaseUrl(url: string) {
    selectedBaseUrl.value = url
    emitCurrentSelection()
  }

  function selectApiKey(key: string) {
    selectedApiKey.value = key
    emitCurrentSelection()
  }

  watch(resetKey, () => {
    clearSelection()
  }, { flush: 'sync' })

  watch([protocol, enabled], ([nextProtocol, nextEnabled], [prevProtocol]) => {
    if (nextProtocol !== prevProtocol) clearSelection()
    if (nextEnabled && nextProtocol) {
      void loadChannels()
    } else if (!nextProtocol) {
      channels.value = []
      loadError.value = ''
    }
  }, { immediate: true })

  onScopeDispose(() => {
    disposed = true
    requestRevision++
  })

  return {
    channels,
    loading,
    loadError,
    selectedChannelId,
    selectedChannel,
    selectedBaseUrl,
    selectedApiKey,
    loadChannels,
    selectChannel,
    selectBaseUrl,
    selectApiKey,
    clearSelection
  }
}
