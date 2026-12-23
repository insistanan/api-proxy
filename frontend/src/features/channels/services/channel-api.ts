// 各协议渠道操作契约；类型与 HTTP 实现分离，避免调用方依赖完整 API 门面。
import type {
  Channel,
  ChannelPayload,
  ChannelDashboardResponse,
  ChannelKeyMetricsHistoryResponse,
  ChannelStatus,
  ChannelsResponse,
  CreatedChannelResponse,
  MappingTargetChannelsResponse,
  ModelsResponse,
  PingResult
} from '@/types'

export {
  API_TABS,
  API_TAB_LABELS,
  CONVERSATION_PROTOCOLS,
  isConversationProtocol,
  type ApiTab,
  type ConversationProtocol
} from '@/types/channel'

/**
 * 定义各组渠道共用的操作方法和返回类型。
 * channels.ts 中的 channelApi 工厂按入口协议生成对应实现。
 */
export interface ChannelApi {
  getChannels(): Promise<ChannelsResponse>
  addChannel(channel: Omit<ChannelPayload, 'status'>): Promise<CreatedChannelResponse>
  updateChannel(id: number, channel: Partial<Channel>, expectedChannelId?: string): Promise<void>
  deleteChannel(id: number, expectedChannelId: string): Promise<void>
  setStatus(channelId: number, status: ChannelStatus, expectedChannelId: string): Promise<void>
  setPromotion(channelId: number, durationSeconds: number, count: number, expectedChannelId: string): Promise<void>
  pingChannel(id: number): Promise<PingResult>
  pingAllChannels(): Promise<Array<{ id: number; name: string; latency: number; status: string }>>
  getChannelKeyMetricsHistory(
    channelId: number,
    duration?: '1h' | '6h' | '24h' | 'today'
  ): Promise<ChannelKeyMetricsHistoryResponse>
  getChannelDashboard(signal?: AbortSignal): Promise<ChannelDashboardResponse>
  listMappingTargets(excludeId?: string): Promise<MappingTargetChannelsResponse>
  listMappingTargetModels(channelId: string): Promise<ModelsResponse>
}
