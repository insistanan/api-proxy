// 认证与首次初始化 API：复用统一 HTTP 基础层。
import { apiJSON, apiRequest } from '@/shared/services/http'

export interface AuthSetupStatus {
  setupRequired: boolean
  accessKeyRequired: boolean
  loginKeyRequired: boolean
}

export const authApi = {
  getStatus: () => apiRequest<AuthSetupStatus>('/auth/status'),
  setup: (accessKey: string, loginKey: string) =>
    apiJSON<{ configured: boolean }>('/auth/setup', 'POST', { accessKey, loginKey })
}
