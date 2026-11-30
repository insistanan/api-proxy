// MCP 只读发现接口。
import { apiRequest } from '@/shared/services/http'
import type { McpListResponse } from '@/types'

export const mcpApi = {
  async getMcp(signal?: AbortSignal): Promise<McpListResponse> {
    return apiRequest('/mcp', { signal })
  }
}
