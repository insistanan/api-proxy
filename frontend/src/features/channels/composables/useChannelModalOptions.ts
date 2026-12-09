import { computed, ref, watch } from 'vue'
import type { Channel, ChannelStatus, ModelSuggestion } from '@/types'
import { settingsApi } from '@/api/settings'
import { API_TAB_LABELS, type ApiTab } from '@/features/channels/services/channel-api'
import type { ChannelModalProps } from '@/features/channels/composables/useChannelModal'
import { apiErrorText } from '@/shared/services/http'

type Option = { title: string; value: string }

const chat = { title: 'Chat', value: 'openai' }
const messages = { title: 'Messages', value: 'claude' }
const responses = { title: 'Responses', value: 'responses' }
const gemini = { title: 'Gemini', value: 'gemini' }
const conversationServices = [chat, messages, responses, gemini]
const openAICompatible = [{ title: 'OpenAI 兼容', value: 'openai' }]

const protocolOptions = {
  messages: { services: conversationServices, quickDefault: 'claude' },
  responses: { services: [{ title: 'Responses (原生接口)', value: 'responses' }, chat, messages, gemini], quickDefault: 'responses' },
  gemini: { services: [gemini, chat, messages, responses], quickDefault: 'gemini' },
  chat: { services: [chat], quickDefault: 'openai' },
  images: { services: conversationServices, quickDefault: 'openai' },
  embeddings: { services: openAICompatible, quickDefault: 'openai' },
  decisions: { services: openAICompatible, quickDefault: 'openai' }
} satisfies Record<ApiTab, { services: Option[]; quickDefault: Channel['serviceType'] }>

export const channelEditorOptions = (kind: ApiTab) => protocolOptions[kind] ?? protocolOptions.messages

export function useChannelModalOptions(props: ChannelModalProps) {
  const suggestions = ref<ModelSuggestion[]>([])
  const modelSuggestionsError = ref('')
  const serviceTypeOptions = computed(() => channelEditorOptions(props.channelType).services.map(option => ({ ...option })))
  const configuredModelOptions = computed(() => suggestions.value
    .filter(entry => entry.protocols.includes(props.channelType))
    .map(({ name }) => ({ title: name, value: name })))

  const channelStatusOptions = [
    { title: '活跃', value: 'active' },
    { title: '熔断', value: 'suspended' },
    { title: '禁用', value: 'disabled' }
  ] satisfies Array<{ title: string; value: ChannelStatus }>

  const proxyModeOptions = [
    { title: '继承全局设置', value: 'inherit' },
    { title: '强制直连', value: 'direct' },
    { title: '使用独立代理', value: 'custom' }
  ]

  const protocolLabel = (kind: ApiTab) => API_TAB_LABELS[kind]

  watch(() => props.show, async (show, _, onCleanup) => {
    suggestions.value = []
    modelSuggestionsError.value = ''
    if (!show) return

    const controller = new AbortController()
    onCleanup(() => controller.abort())
    try {
      const entries = await settingsApi.getModelSuggestions(controller.signal)
      if (!controller.signal.aborted) suggestions.value = entries
    } catch (error) {
      if (!controller.signal.aborted) modelSuggestionsError.value = apiErrorText(error)
    }
  }, { immediate: true })

  return {
    serviceTypeOptions,
    configuredModelOptions,
    modelSuggestionsError,
    channelStatusOptions,
    proxyModeOptions,
    protocolLabel
  }
}
