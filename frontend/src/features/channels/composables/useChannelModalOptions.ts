// 渠道弹窗的入口选项：按协议类型派生服务类型、源模型候选与状态/代理等静态选项，无网络请求。
import { computed } from 'vue'
import type { Channel, ChannelStatus } from '@/api'
import { imagesModelOptions } from '@/features/channels/utils/imagesChannelProtocol'
import { API_TAB_LABELS, type ApiTab } from '@/features/channels/services/channel-api'
import type { ChannelModalProps } from '@/features/channels/composables/useChannelModal'

type Option = { title: string; value: string }

const chat = { title: 'Chat', value: 'openai' }
const messages = { title: 'Messages', value: 'claude' }
const responses = { title: 'Responses', value: 'responses' }
const gemini = { title: 'Gemini', value: 'gemini' }
const conversationServices = [chat, messages, responses, gemini]
const openAICompatible = [{ title: 'OpenAI 兼容', value: 'openai' }]

const protocolOptions = {
  messages: {
    services: conversationServices, quickDefault: 'claude',
    models: ['opus', 'sonnet', 'haiku'], target: 'claude-3-5-sonnet'
  },
  responses: {
    services: [{ title: 'Responses (原生接口)', value: 'responses' }, chat, messages], quickDefault: 'responses',
    models: ['codex', 'gpt-5', 'gpt-5.2', 'gpt-5.3', 'gpt-5.3-codex', 'gpt-5.4', 'gpt-5.4-mini',
      'gpt-5.5', 'gpt-5.6-luna', 'gpt-5.6-sol', 'gpt-5.6-terra'],
    target: 'gpt-5.1-codex-max'
  },
  gemini: {
    services: [gemini, chat, messages, responses], quickDefault: 'gemini',
    models: ['gemini-flash', 'gemini-pro'], target: 'gemini-2.0-flash'
  },
  chat: {
    services: [chat], quickDefault: 'openai',
    models: ['gpt-4o', 'gpt-4.1', 'gpt-5', 'o3', 'o4-mini'], target: 'gpt-4.1'
  },
  images: {
    services: conversationServices, quickDefault: 'openai',
    models: imagesModelOptions, target: 'sensenova-u1.5-lite'
  },
  embeddings: {
    services: openAICompatible, quickDefault: 'openai',
    models: ['text-embedding-3-small', 'text-embedding-3-large', 'text-embedding-ada-002'], target: 'text-embedding-3-small'
  },
  decisions: {
    services: openAICompatible, quickDefault: 'openai', models: ['cloudflare/clef'], target: 'cloudflare/clef'
  }
} satisfies Record<ApiTab, { services: Option[]; quickDefault: Channel['serviceType']; models: readonly (Option | string)[]; target: string }>

export const channelEditorOptions = (kind: ApiTab) => protocolOptions[kind] ?? protocolOptions.messages

export function useChannelModalOptions(props: ChannelModalProps) {
  const options = computed(() => channelEditorOptions(props.channelType))
  const serviceTypeOptions = computed(() => options.value.services.map(option => ({ ...option })))
  const allSourceModelOptions = computed(() =>
    options.value.models.map(model => typeof model === 'string' ? { title: model, value: model } : model)
  )
  const sourceModelOptions = computed(() => [
    { title: '*（任意源模型）', value: '*' },
    ...allSourceModelOptions.value
  ])
  const targetModelPlaceholder = computed(() => `例如：${options.value.target}`)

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

  return {
    serviceTypeOptions,
    allSourceModelOptions,
    sourceModelOptions,
    targetModelPlaceholder,
    channelStatusOptions,
    proxyModeOptions,
    protocolLabel
  }
}
