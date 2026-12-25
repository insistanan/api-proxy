import { computed, ref, watch } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import type { ModelSuggestion } from '@/types'
import { settingsApi } from '@/api/settings'
import { API_TAB_LABELS, type ApiTab } from '@/types/channel'
import type { ChannelModalProps } from '@/features/channels/composables/channelModalTypes'
import { apiErrorText } from '@/shared/services/http'
import {
  channelEditorOptions,
  channelStatusOptions,
  proxyModeOptions
} from '@/features/channels/utils/channelEditorOptions'

export function useChannelModalOptions(props: ChannelModalProps) {
  const suggestions = ref<ModelSuggestion[]>([])
  const modelSuggestionsError = ref('')
  const serviceTypeOptions = computed(() =>
    channelEditorOptions(props.channelType).services.map(option => ({ ...option }))
  )
  const configuredModelOptions = computed(() =>
    suggestions.value
      .filter(entry => entry.protocols.includes(props.channelType))
      .map(({ name }) => ({ title: name, value: name }))
  )

  const protocolLabel = (kind: ApiTab) => API_TAB_LABELS[kind]

  const suggestionReads = useLatestLoad()
  watch(
    () => props.show,
    show => {
      suggestionReads.invalidate()
      suggestions.value = []
      modelSuggestionsError.value = ''
      if (!show) return

      return suggestionReads.run(
        signal => settingsApi.getModelSuggestions(signal),
        entries => {
          suggestions.value = entries
        },
        error => {
          modelSuggestionsError.value = apiErrorText(error)
        }
      )
    },
    { immediate: true }
  )

  return {
    serviceTypeOptions,
    configuredModelOptions,
    modelSuggestionsError,
    channelStatusOptions,
    proxyModeOptions,
    protocolLabel
  }
}
