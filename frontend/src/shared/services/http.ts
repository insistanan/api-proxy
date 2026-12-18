// HTTP 基础层：统一鉴权、响应解析和已提交错误语义；业务端点在领域服务中声明。
import { useAuthStore } from '@/shared/stores/auth'

export class ApiError extends Error {
  readonly status: number
  readonly details?: unknown
  /** 业务错误码（如 CONFIG_COMMITTED：配置已原子提交但收尾失败）。 */
  readonly code?: string
  /**
   * 配置写操作是否已过提交点（文件已写入，内存与磁盘一致）。
   * 为 true 时不得按"未提交"自动重试（一次新增会被重试成两次），
   * 应提示用户刷新查看实际状态。
   */
  readonly committed?: boolean

  constructor(message: string, status: number, details?: unknown, code?: string, committed?: boolean) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.details = details
    this.code = code
    this.committed = committed
  }
}

// 从环境变量读取配置
const getApiBase = () => {
  // 在生产环境中，API调用会直接请求当前域名
  if (import.meta.env.PROD) {
    return '/api'
  }

  // 在开发环境中，支持从环境变量配置后端地址
  const backendUrl = import.meta.env.VITE_BACKEND_URL
  const apiBasePath = import.meta.env.VITE_API_BASE_PATH || '/api'

  if (backendUrl) {
    return `${backendUrl}${apiBasePath}`
  }

  // fallback到默认配置
  return '/api'
}

const API_BASE = getApiBase()

// 打印当前API配置（仅开发环境）
if (import.meta.env.DEV) {
  console.log('🔗 API Configuration:', {
    API_BASE,
    BACKEND_URL: import.meta.env.VITE_BACKEND_URL,
    IS_DEV: import.meta.env.DEV,
    IS_PROD: import.meta.env.PROD
  })
}

async function parseResponseBody(response: Response, strict = false): Promise<unknown> {
  const text = await response.text()
  if (!text && !strict) return null
  try {
    const value: unknown = JSON.parse(text)
    if (strict && (value === null || typeof value !== 'object')) throw new Error('期望 JSON 对象或数组')
    return value
  } catch {
    if (strict)
      throw new ApiError(
        '接口未返回有效的 JSON 对象或数组，请刷新核对服务状态',
        response.status,
        undefined,
        'INVALID_RESPONSE'
      )
    return text
  }
}

// 管理接口既有字符串错误，也有协议风格的 error.message；只在这一处解析。
function responseErrorMessage(body: unknown): string | undefined {
  if (typeof body === 'string') return body
  if (!body || typeof body !== 'object') return undefined
  if ('error' in body) {
    const error = body.error
    if (typeof error === 'string') return error
    if (error && typeof error === 'object' && 'message' in error && typeof error.message === 'string') {
      return error.message
    }
  }
  if ('message' in body && typeof body.message === 'string') return body.message
  return undefined
}

/** 正文消费与认证检查在同一请求内完成。 */
export function apiReadResponse<T>(
  url: string,
  read: (response: Response) => T | Promise<T>,
  options: RequestInit = {}
): Promise<T> {
  return authorizedFetch(`${API_BASE}${url}`, options, read)
}

/** 管理接口的原始响应入口，流式请求也复用相同的鉴权和错误处理。 */
export function apiStreamRequest(url: string, options: RequestInit = {}): Promise<Response> {
  return apiReadResponse(url, response => response, options)
}

/** 控制台模型调用走管理入口，浏览器只持有登录密码。 */
export function proxyStreamRequest(url: string, options: RequestInit = {}): Promise<Response> {
  return apiStreamRequest(`/console${url}`, options)
}

async function authorizedFetch<T>(
  fullUrl: string,
  options: RequestInit,
  read: (response: Response) => T | Promise<T>,
  timeout?: number
): Promise<T> {
  const authStore = useAuthStore()
  const generation = authStore.generation
  const apiKey = authStore.apiKey
  const headers = new Headers(options.headers)
  if (!headers.has('Content-Type') && !(options.body instanceof FormData))
    headers.set('Content-Type', 'application/json')
  const signals = [
    options.signal,
    authStore.requestSignal,
    timeout === undefined ? undefined : AbortSignal.timeout(timeout)
  ].filter((signal): signal is AbortSignal => !!signal)
  const signal = AbortSignal.any(signals)
  const assertCurrent = () => {
    signal.throwIfAborted()
    if (generation !== authStore.generation || apiKey !== authStore.apiKey)
      throw new DOMException('认证会话已更改', 'AbortError')
  }

  // 从 AuthStore 获取 API 密钥并添加到请求头
  if (apiKey) {
    headers.set('x-api-key', apiKey)
  }

  assertCurrent()
  const response = await fetch(fullUrl, {
    ...options,
    headers,
    signal
  })
  assertCurrent()

  if (!response.ok) {
    const errorBody = await parseResponseBody(response)
    assertCurrent()
    const errorMessage = responseErrorMessage(errorBody) || `Request failed (${response.status})`

    // 只有管理鉴权本身失败才清除登录信息。控制台代理已通过管理鉴权后，
    // 上游模型或渠道也可能返回 401，这类错误不能把用户踢回登录框。
    if (response.status === 401) {
      const adminAuthVerified = response.headers.get('X-Admin-Auth-Verified') === 'true'
      if (!adminAuthVerified) {
        // 待验证凭据交给认证流程处理；业务会话失效统一触发清理。
        if (authStore.isAuthenticated) authStore.clearAuth()
        if (import.meta.env.DEV) console.warn('🔒 管理台认证失败 - 时间:', new Date().toISOString())
        throw new ApiError('认证失败，请重新输入浏览器控制台密码', response.status, errorBody)
      }
      throw new ApiError(errorMessage, response.status, errorBody)
    }

    // 提取后端的业务错误码与已提交标记。
    const fields = errorBody && typeof errorBody === 'object' ? (errorBody as Record<string, unknown>) : {}
    const errorCode = typeof fields.code === 'string' ? fields.code : undefined
    const committed = typeof fields.committed === 'boolean' ? fields.committed : undefined

    throw new ApiError(errorMessage, response.status, errorBody, errorCode, committed)
  }

  // 正文读取也属于同一次认证会话；即使读取方忽略取消，迟到结果也不能交付。
  const result = await read(response)
  assertCurrent()
  return result
}

export function apiDownload(url: string, value: unknown): Promise<Blob> {
  return apiReadResponse(url, response => response.blob(), { method: 'POST', body: JSON.stringify(value) })
}

export function apiRequest<T = unknown>(url: string, options: RequestInit = {}): Promise<T> {
  const reading = !options.method || ['GET', 'HEAD'].includes(options.method.toUpperCase())
  return authorizedFetch(
    `${API_BASE}${url}`,
    options,
    async response => {
      const result = response.status === 204 ? null : await parseResponseBody(response, true)
      return result as T
    },
    reading ? 30_000 : undefined
  )
}

export function apiJSON<T = unknown>(
  url: string,
  method: 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  value: unknown,
  options?: Omit<RequestInit, 'method' | 'body'>
): Promise<T> {
  return apiRequest(url, { ...options, method, body: JSON.stringify(value) })
}

export function apiEndpoint<T>(url: string, method?: 'POST' | 'PUT' | 'PATCH' | 'DELETE'): () => Promise<T> {
  return () => apiRequest(url, method ? { method } : undefined)
}

export function apiJSONEndpoint<I, T>(
  url: string,
  method: 'POST' | 'PUT' | 'PATCH' | 'DELETE'
): (value: I) => Promise<T> {
  return value => apiJSON(url, method, value)
}

/** 写入已完成和读取刷新失败必须在提示中保留提交边界。 */
export function apiErrorText(error: unknown, fallback?: string): string {
  let message = error instanceof Error ? error.message || (fallback ?? '') : (fallback ?? String(error))
  if (
    error instanceof ApiError &&
    error.details &&
    typeof error.details === 'object' &&
    'detail' in error.details &&
    typeof error.details.detail === 'string'
  )
    message += `：${error.details.detail}`
  return error instanceof ApiError && error.committed
    ? `${message}（变更已写入，请刷新核对实际状态，请勿重复提交）`
    : message
}
