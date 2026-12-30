import type { ConversationProtocol } from '@/features/channels'
import type { ApiTab } from '@/types'

export function conversationProtocolFor(type: ApiTab): ConversationProtocol {
  return type === 'images' || type === 'embeddings' || type === 'decisions' ? 'chat' : type
}

function createAgentProtocols(gemini: { title: string; value: string }) {
  const protocols: Record<ConversationProtocol, { title: string; value: string; color: string }> = {
    messages: { title: 'Anthropic Messages', value: 'anthropic-messages', color: 'success' },
    chat: { title: 'OpenAI Completions', value: 'openai-completions', color: 'info' },
    responses: { title: 'OpenAI Responses', value: 'openai-responses', color: 'primary' },
    gemini: { ...gemini, color: 'deep-purple' }
  }
  const byAPI = new Map(
    Object.entries(protocols).map(
      ([protocol, option]) => [option.value, { ...option, protocol: protocol as ConversationProtocol }] as const
    )
  )
  return {
    options: Object.values(protocols),
    apiFor: (type: ApiTab) => protocols[conversationProtocolFor(type)].value,
    conversationFor: (api?: string) => byAPI.get(api ?? '')?.protocol ?? null,
    label: (api: string) => byAPI.get(api)?.title ?? api,
    color: (api: string) => byAPI.get(api)?.color ?? 'default'
  }
}

export const dshProtocols = createAgentProtocols({ title: 'Gemini Generate Content', value: 'gemini-generate-content' })
export const piProtocols = createAgentProtocols({ title: 'Google Generative AI', value: 'google-generative-ai' })
export const piRoamProtocols = {
  ...piProtocols,
  options: [
    ...piProtocols.options,
    { title: 'Mistral Conversations', value: 'mistral-conversations', color: 'default' }
  ]
}
