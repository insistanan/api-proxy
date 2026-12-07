// 兼容聚合入口；业务代码使用 @/api/<领域>，契约类型直接引用 @/types。
import { channelsApi } from '@/api/channels'
import { observabilityApi } from '@/api/observability'
import { securityGateApi } from '@/api/security'
import { settingsApi } from '@/api/settings'
import { clientConfigApi } from '@/api/clients'
import { skillsApi } from '@/api/skills'
import { mcpApi } from '@/api/mcp'

export { ApiError } from '@/shared/services/http'
export { fetchHealth, type HealthResponse } from '@/shared/services/health'
export { channelApiByType, fetchUpstreamModels, testChannel, testChannelWithModel, API_TABS, API_TAB_LABELS, type ChannelApi, type TestChannelContext } from '@/api/channels'
export * from '@/types'

export const api = {
  ...channelsApi,
  ...observabilityApi,
  ...securityGateApi,
  ...settingsApi,
  ...clientConfigApi,
  ...skillsApi,
  ...mcpApi
}

export default api
