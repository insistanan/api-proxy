// 渠道弹窗的入口选项：按协议类型派生服务类型、源模型候选与状态/代理等静态选项，无网络请求。
import { computed } from 'vue'
import type { ChannelStatus } from '@/api'
import { imagesModelOptions } from '@/features/channels/utils/imagesChannelProtocol'
import { API_TAB_LABELS, type ApiTab } from '@/features/channels/services/channel-api'
import type { ChannelModalProps } from '@/features/channels/composables/useChannelModal'

export function useChannelModalOptions(props: ChannelModalProps) {
  // 服务类型选项 - 根据渠道类型动态显示
  const serviceTypeOptions = computed(() => {
    if (props.channelType === 'gemini') {
      return [
        { title: 'Gemini', value: 'gemini' },
        { title: 'Chat', value: 'openai' },
        { title: 'Messages', value: 'claude' },
        { title: 'Responses', value: 'responses' }
      ]
    }
    if (props.channelType === 'chat') {
      return [
        { title: 'Chat', value: 'openai' }
      ]
    }
    if (props.channelType === 'embeddings' || props.channelType === 'decisions') {
      return [
        { title: 'OpenAI 兼容', value: 'openai' }
      ]
    }
    if (props.channelType === 'responses') {
      return [
        { title: 'Responses (原生接口)', value: 'responses' },
        { title: 'Chat', value: 'openai' },
        { title: 'Messages', value: 'claude' }
      ]
    } else {
      return [
        { title: 'Chat', value: 'openai' },
        { title: 'Messages', value: 'claude' },
        { title: 'Responses', value: 'responses' },
        { title: 'Gemini', value: 'gemini' }
      ]
    }
  })

  // 全部源模型选项 - 根据渠道类型动态显示
  const allSourceModelOptions = computed(() => {
    if (props.channelType === 'images') {
      return [...imagesModelOptions]
    }
    if (props.channelType === 'gemini') {
      // Gemini API 常用模型别名（模糊匹配，无需指定版本）
      return [
        { title: 'gemini-flash', value: 'gemini-flash' },
        { title: 'gemini-pro', value: 'gemini-pro' },
      ]
    }
    if (props.channelType === 'responses') {
      // Responses API (Codex) 常用模型名称（模糊匹配，无需指定版本）
      return [
        { title: 'codex', value: 'codex' },
        { title: 'gpt-5', value: 'gpt-5' },
        { title: 'gpt-5.2', value: 'gpt-5.2' },
        { title: 'gpt-5.3', value: 'gpt-5.3' },
        { title: 'gpt-5.3-codex', value: 'gpt-5.3-codex' },
        { title: 'gpt-5.4', value: 'gpt-5.4' },
        { title: 'gpt-5.4-mini', value: 'gpt-5.4-mini' },
        { title: 'gpt-5.5', value: 'gpt-5.5' },
        { title: 'gpt-5.6-luna', value: 'gpt-5.6-luna' },
        { title: 'gpt-5.6-sol', value: 'gpt-5.6-sol' },
        { title: 'gpt-5.6-terra', value: 'gpt-5.6-terra' },
      ]
    }
    if (props.channelType === 'embeddings') {
      return [
        { title: 'text-embedding-3-small', value: 'text-embedding-3-small' },
        { title: 'text-embedding-3-large', value: 'text-embedding-3-large' },
        { title: 'text-embedding-ada-002', value: 'text-embedding-ada-002' },
      ]
    }
    if (props.channelType === 'decisions') {
      return [
        { title: 'cloudflare/clef', value: 'cloudflare/clef' },
      ]
    }
    if (props.channelType === 'chat') {
      return [
        { title: 'gpt-4o', value: 'gpt-4o' },
        { title: 'gpt-4.1', value: 'gpt-4.1' },
        { title: 'gpt-5', value: 'gpt-5' },
        { title: 'o3', value: 'o3' },
        { title: 'o4-mini', value: 'o4-mini' },
      ]
    } else {
      // Messages API (Claude) 常用模型别名（模糊匹配，无需指定版本）
      return [
        { title: 'opus', value: 'opus' },
        { title: 'sonnet', value: 'sonnet' },
        { title: 'haiku', value: 'haiku' }
      ]
    }
  })

  // 可选的源模型选项
  // 允许重复选择同一个源模型，以便为其继续追加多个目标模型
  const sourceModelOptions = computed(() => [
    { title: '*（任意源模型）', value: '*' },
    ...allSourceModelOptions.value
  ])

  const targetModelPlaceholder = computed(() => {
    if (props.channelType === 'images') {
      return '例如：sensenova-u1.5-lite'
    }
    if (props.channelType === 'embeddings') {
      return '例如：text-embedding-3-small'
    }
    if (props.channelType === 'decisions') {
      return '例如：cloudflare/clef'
    }
    if (props.channelType === 'gemini') {
      return '例如：gemini-2.0-flash'
    }
    if (props.channelType === 'responses') {
      return '例如：gpt-5.1-codex-max'
    }
    if (props.channelType === 'chat') {
      return '例如：gpt-4.1'
    } else {
      return '例如：claude-3-5-sonnet'
    }
  })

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
