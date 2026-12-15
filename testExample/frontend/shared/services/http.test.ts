import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAuthStore } from '@/shared/stores/auth'
import { apiRequest, apiReadResponse, proxyStreamRequest, ApiError } from '@/shared/services/http'

beforeEach(() => {
  setActivePinia(createPinia())
  const entries = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => entries.set(key, value),
    removeItem: (key: string) => entries.delete(key)
  })
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('认证生命周期', () => {
  it('凭据恢复与输入均不会提前发布已认证状态', () => {
    localStorage.setItem('api-proxy-auth', JSON.stringify({ apiKey: 'current' }))
    localStorage.setItem('proxyAccessKey', 'old')
    const auth = useAuthStore()
    auth.initializeAuth()
    expect(auth.apiKey).toBe('current')
    expect(localStorage.getItem('proxyAccessKey')).toBeNull()
    expect(auth.isAuthenticated).toBe(false)
    auth.confirmAuthentication(auth.generation)
    expect(auth.isAuthenticated).toBe(true)
    auth.setApiKey('next')
    expect(auth.isAuthenticated).toBe(false)
  })

  it('锁定到期不依赖响应式时间更新', () => {
    const now = vi.spyOn(Date, 'now').mockReturnValue(1000)
    const auth = useAuthStore()
    auth.rejectAuthentication(false, 1)
    expect(auth.lockoutSeconds()).toBe(300)
    now.mockReturnValue(301001)
    expect(auth.lockoutSeconds()).toBe(0)
    auth.clearExpiredLockout()
    expect(auth.authAttempts).toBe(0)
    expect(auth.authLockoutTime).toBeNull()
  })

  it('旧请求的 401 不能注销新登录', async () => {
    let finish!: (value: Response) => void
    vi.stubGlobal(
      'fetch',
      vi.fn(
        () =>
          new Promise<Response>(resolve => {
            finish = resolve
          })
      )
    )
    const auth = useAuthStore()
    auth.setApiKey('old')
    auth.confirmAuthentication(auth.generation)
    const pending = apiRequest('/old')
    const rejected = expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    auth.setApiKey('new')
    auth.confirmAuthentication(auth.generation)
    finish(new Response('{"error":"expired"}', { status: 401 }))
    await rejected
    expect(auth.apiKey).toBe('new')
    expect(auth.isAuthenticated).toBe(true)
  })

  it('注销后，即使正文忽略取消并晚到，也不能返回业务结果', async () => {
    let finish!: (value: string) => void
    const response = new Response('{}')
    vi.spyOn(response, 'text').mockImplementation(
      () =>
        new Promise(resolve => {
          finish = resolve
        })
    )
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(response))
    const auth = useAuthStore()
    const pending = apiRequest('/data')
    const rejected = expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    await vi.waitFor(() => expect(response.text).toHaveBeenCalled())
    auth.clearAuth()
    finish('{"secret":"old-session"}')
    await rejected
  })

  it('认证切换后丢弃忽略取消的下载正文', async () => {
    let finish!: (value: Blob) => void
    let started!: () => void
    const reading = new Promise<void>(resolve => {
      started = resolve
    })
    const response = new Response('{}')
    vi.spyOn(response, 'blob').mockImplementation(() => {
      started()
      return new Promise(resolve => {
        finish = resolve
      })
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(response))
    const auth = useAuthStore()
    const pending = apiReadResponse('/download', response => response.blob())
    const rejected = expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    await reading
    auth.clearAuth()
    finish(new Blob(['old-session']))
    await rejected
  })
})

describe('管理 HTTP 响应契约', () => {
  it.each([
    [{ error: '保存失败', code: 'CONFIG_COMMITTED', committed: true }, '保存失败', 'CONFIG_COMMITTED', true],
    [{ error: { message: '上游拒绝' } }, '上游拒绝', undefined, undefined],
    [{ error: null, message: '目标不存在' }, '目标不存在', undefined, undefined],
    ['网关暂时不可用', '网关暂时不可用', undefined, undefined],
    [{ message: '保存失败', code: 1, committed: 'false' }, '保存失败', undefined, undefined]
  ])('保留错误信息与可信的提交标记 %#', async (body, message, code, committed) => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify(body), { status: 500 })))
    await expect(apiRequest('/data')).rejects.toMatchObject({ message, code, committed, status: 500 })
  })

  it.each(['', '<html>登录页</html>', '{"truncated":', 'null'])('拒绝无效成功体 %s', async body => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(body)))
    await expect(apiRequest('/data')).rejects.toMatchObject({ code: 'INVALID_RESPONSE' })
  })

  it.each([200, 401])('正文读取期间切换认证，丢弃迟到的 %s 正文', async status => {
    let finish!: (value: string) => void
    let started!: () => void
    const reading = new Promise<void>(resolve => {
      started = resolve
    })
    const response = new Response(null, { status })
    vi.spyOn(response, 'text').mockImplementation(() => {
      started()
      return new Promise<string>(resolve => {
        finish = resolve
      })
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(response))
    const auth = useAuthStore()
    auth.setApiKey('old-key')
    auth.confirmAuthentication(auth.generation)
    const pending = apiRequest('/data')
    const rejected = expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    await reading
    auth.setApiKey('new-key')
    auth.confirmAuthentication(auth.generation)
    finish('{"value":"old session"}')
    await rejected
    expect(auth.apiKey).toBe('new-key')
    expect(auth.isAuthenticated).toBe(true)
  })

  it('保留 Headers 和元组头部，204 独立返回空结果', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response(null, { status: 204 })))
    vi.stubGlobal('fetch', fetch)
    for (const headers of [new Headers({ 'X-Custom': 'value' }), [['X-Custom', 'value']] as [string, string][]]) {
      await expect(apiRequest('/empty', { headers })).resolves.toBeNull()
      expect((fetch.mock.lastCall?.[1] as RequestInit).headers).toBeInstanceOf(Headers)
      expect(new Headers((fetch.mock.lastCall?.[1] as RequestInit).headers).get('X-Custom')).toBe('value')
    }
  })
})

describe('proxyStreamRequest', () => {
  it('通过控制台入口调用模型、注入登录密码并保留原始响应', async () => {
    const mockFetch = vi.fn().mockResolvedValue(new Response('data: ok\n\n', { status: 200 }))
    vi.stubGlobal('fetch', mockFetch)
    const auth = useAuthStore()
    auth.setApiKey('secret-key')
    auth.confirmAuthentication(auth.generation)

    const resp = await proxyStreamRequest('/v1/messages', {
      method: 'POST',
      headers: { 'x-proxy-purpose': 'quick_test' },
      body: '{}'
    })

    expect(await resp.text()).toBe('data: ok\n\n')
    const [url, init] = mockFetch.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/console/v1/messages')
    const headers = new Headers(init.headers)
    expect(headers.get('x-api-key')).toBe('secret-key')
    expect(headers.get('x-proxy-purpose')).toBe('quick_test')
    expect(headers.get('content-type')).toBe('application/json')
  })

  it('管理鉴权失败的 401 会清理认证并抛出登录错误', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('{"error":"invalid key"}', { status: 401 })))
    const auth = useAuthStore()
    auth.setApiKey('expired-key')
    auth.confirmAuthentication(auth.generation)

    await expect(proxyStreamRequest('/v1/messages')).rejects.toMatchObject({
      name: 'ApiError',
      status: 401,
      message: '认证失败，请重新输入浏览器控制台密码'
    })
    expect(auth.isAuthenticated).toBe(false)
    expect(auth.apiKey).toBeNull()
  })

  it('已通过管理鉴权的上游 401 不清理认证', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response('{"error":"upstream key rejected"}', {
          status: 401,
          headers: { 'X-Admin-Auth-Verified': 'true' }
        })
      )
    )
    const auth = useAuthStore()
    auth.setApiKey('console-key')
    auth.confirmAuthentication(auth.generation)

    await expect(proxyStreamRequest('/v1/messages')).rejects.toMatchObject({
      name: 'ApiError',
      status: 401,
      message: 'upstream key rejected'
    })
    expect(auth.isAuthenticated).toBe(true)
    expect(auth.apiKey).toBe('console-key')
  })

  it('未完成认证时的 401 不清空待验证密钥', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('{"error":"unauthorized"}', { status: 401 })))
    const auth = useAuthStore()
    auth.setApiKey('pending-key')
    expect(auth.isAuthenticated).toBe(false)

    await expect(proxyStreamRequest('/v1/messages')).rejects.toBeInstanceOf(ApiError)
    expect(auth.apiKey).toBe('pending-key')
  })

  it('请求途中认证代次变更时拒绝旧响应且不影响新会话', async () => {
    let finish!: (value: Response) => void
    vi.stubGlobal(
      'fetch',
      vi.fn(
        () =>
          new Promise<Response>(resolve => {
            finish = resolve
          })
      )
    )
    const auth = useAuthStore()
    auth.setApiKey('old-key')
    auth.confirmAuthentication(auth.generation)

    const pending = proxyStreamRequest('/v1/messages')
    const rejected = expect(pending).rejects.toMatchObject({ name: 'AbortError' })

    auth.setApiKey('new-key')
    auth.confirmAuthentication(auth.generation)
    finish(new Response('{"error":"expired"}', { status: 401 }))

    await rejected
    expect(auth.isAuthenticated).toBe(true)
    expect(auth.apiKey).toBe('new-key')
  })

  it.each([
    [
      JSON.stringify({ error: '上游限流', code: 'RATE_LIMITED', committed: false }),
      429,
      '上游限流',
      'RATE_LIMITED',
      false
    ],
    [JSON.stringify({ error: { message: '模型不可用' } }), 503, '模型不可用', undefined, undefined],
    [JSON.stringify({ message: '参数无效' }), 400, '参数无效', undefined, undefined],
    ['plain gateway error', 502, 'plain gateway error', undefined, undefined],
    ['', 504, 'Request failed (504)', undefined, undefined]
  ])('按统一规则解析错误响应 %#', async (body, status, message, code, committed) => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(body, { status })))
    await expect(proxyStreamRequest('/v1/messages')).rejects.toMatchObject({
      name: 'ApiError',
      status,
      message,
      code,
      committed
    })
  })
})
