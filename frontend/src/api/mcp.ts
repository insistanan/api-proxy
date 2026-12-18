// MCP 统一管理接口，列表与目标客户端的修订均由后端核对。
import { apiRequest } from '@/shared/services/http'
import type { McpAdoption, McpListResponse, McpSaveResponse, McpServer, McpToggleRequest } from '@/types'

export const mcpApi = {
  async getMcp(signal?: AbortSignal): Promise<McpListResponse> {
    return apiRequest('/mcp', { signal })
  },
  async toggleMcp(request: McpToggleRequest, signal?: AbortSignal): Promise<McpSaveResponse> {
    return apiRequest('/mcp/toggle', { method: 'POST', body: JSON.stringify(request), signal })
  },
  async saveMcp(
    revision: string,
    servers: McpServer[],
    adoptions: McpAdoption[] = [],
    signal?: AbortSignal
  ): Promise<McpSaveResponse> {
    return apiRequest('/mcp', { method: 'PUT', body: JSON.stringify({ revision, servers, adoptions }), signal })
  }
}
