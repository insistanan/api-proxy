// 渠道领域入口：仅装配渠道服务与协议操作，不加载其他业务。
import { channelsApi } from '@/features/channels/services/channels'
import type { ApiTab, ModelsResponse, UpstreamModelsRequest } from '@/types'
import type { ChannelApi } from '@/features/channels/services/channel-api'

export { channelsApi }
export { testChannel, testChannelWithModel, type TestChannelContext } from '@/features/channels/services/channel-test'
export { API_TABS, API_TAB_LABELS } from '@/features/channels/services/channel-api'
export type { ChannelApi } from '@/features/channels/services/channel-api'

export function fetchUpstreamModels(
  baseUrl: string,
  apiKey: string = '',
  serviceType?: string,
  options: Omit<UpstreamModelsRequest, 'baseUrl' | 'apiKey' | 'serviceType'> = {}
): Promise<ModelsResponse> {
  return channelsApi.discoverUpstreamModels({
    baseUrl,
    apiKey,
    serviceType,
    ...options
  })
}

export function channelApiByType(type: ApiTab): ChannelApi {
  return channelsApi.channelApi(type)
}
