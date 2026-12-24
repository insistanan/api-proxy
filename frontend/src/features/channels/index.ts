// 渠道模块供跨业务与应用装配使用的稳定出口。
export { API_TABS, API_TAB_LABELS, CONVERSATION_PROTOCOLS } from '@/types/channel'
export type { ConversationProtocol } from '@/types/channel'
export { channelsApi, channelApiByType, getModelAvailability } from '@/api/channels'
