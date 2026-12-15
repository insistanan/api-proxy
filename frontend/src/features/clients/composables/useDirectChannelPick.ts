import { computed, ref, watch, type Ref } from 'vue'
import { channelsApi } from '@/features/channels'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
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
  const reads = useLatestLoad(loading)

  const selectedChannel = computed(() => channels.value.find(item => item.id === selectedChannelId.value) ?? null)

  function clearSelection() {
    selectedChannelId.value = null
    selectedBaseUrl.value = ''
    selectedApiKey.value = ''
  }

  function loadChannels() {
    reads.invalidate()
    const currentProtocol = protocol.value
    loadError.value = ''
    if (!enabled.value || !currentProtocol) {
      channels.value = []
      return
    }
    return reads.run(
      signal => channelsApi.getChannelDashboard(currentProtocol, signal),
      dashboard => {
        channels.value = filterDirectChannels(dashboard, currentProtocol)
        if (selectedChannelId.value && !selectedChannel.value) clearSelection()
      },
      error => {
        channels.value = []
        loadError.value = apiErrorText(error)
      }
    )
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
    const channel = selectedChannel.value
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

  watch(
    resetKey,
    () => {
      clearSelection()
      void loadChannels()
    },
    { flush: 'sync' }
  )

  watch(
    [protocol, enabled],
    ([nextProtocol, nextEnabled], [prevProtocol]) => {
      reads.invalidate()
      if (nextProtocol !== prevProtocol) clearSelection()
      if (nextEnabled && nextProtocol) {
        void loadChannels()
      } else if (!nextProtocol) {
        channels.value = []
        loadError.value = ''
      }
    },
    { immediate: true, flush: 'sync' }
  )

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
