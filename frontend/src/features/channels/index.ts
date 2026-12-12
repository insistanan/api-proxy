// 渠道模块供跨业务与应用装配使用的稳定出口。
export { API_TABS, API_TAB_LABELS, CONVERSATION_PROTOCOLS } from '@/features/channels/services/channel-api'
export type { ChannelApi, ConversationProtocol } from '@/features/channels/services/channel-api'
export { channelsApi, channelApiByType, fetchUpstreamModels } from '@/features/channels/services/channels'
export { getModelAvailability } from '@/features/channels/services/model-availability'
