import { afterEach, describe, expect, it, vi } from 'vitest'
import { effectScope, reactive, ref } from 'vue'
import { defaultChannelForm } from '@/features/channels/composables/useChannelEditor'
import { useURLLatency } from '@/features/channels/composables/useURLLatency'
import { apiRequest } from '@/shared/services/http'
import type { URLProbeResult } from '@/features/channels/services/url-latency'

vi.mock('@/shared/services/http', () => ({ apiRequest: vi.fn() }))
const request = vi.mocked(apiRequest)
const scopes: ReturnType<typeof effectScope>[] = []
afterEach(() => { scopes.splice(0).forEach(scope => scope.stop()); vi.resetAllMocks() })

function setup(values = ['slow', 'disabled', 'fast', 'failed']) {
  const scope = effectScope()
  scopes.push(scope)
  const form = reactive(defaultChannelForm('messages'))
  form.disabledBaseUrls = ['disabled']
  form.apiKeys = ['private-key']
  const urls = ref(values)
  const write = vi.fn((values: string[]) => { urls.value = values })
  const probe = scope.run(() => useURLLatency(form, urls, write))!
  return { form, urls, write, probe, scope }
}

const result = (latencyMs: number): URLProbeResult => ({ reachable: true, latencyMs, statusCode: 401 })

describe('URL 测速草稿', () => {
  it('批量探测启用项、按延迟排序，保留禁用项位置并不发送 Key', async () => {
    const { form, urls, write, probe } = setup()
    form.proxyMode = 'custom'
    form.httpVersion = 'http1'
    form.proxyUrl = 'http://localhost:7897'
    request.mockImplementation(async (_path, options) => {
      const body = JSON.parse(options!.body as string)
      expect(body).not.toHaveProperty('apiKeys')
      expect(body.proxyUrl).toBe(form.proxyUrl)
      expect(body.httpVersion).toBe('http1')
      return body.baseUrl === 'failed'
        ? { reachable: false, statusCode: 503, latencyMs: 1, error: 'HTTP 503' }
        : result(body.baseUrl === 'fast' ? 12 : 300)
    })
    await probe.measure()
    expect(request).toHaveBeenCalledTimes(3)
    expect(urls.value).toEqual(['fast', 'disabled', 'slow', 'failed'])
    expect(write).toHaveBeenCalledOnce()
    expect(probe.notice.value).toContain('保存渠道后生效')
  })

  it('单独测速不排序，失败不伪造延迟成功，全部失败保留顺序', async () => {
    const { urls, write, probe } = setup()
    request.mockResolvedValueOnce(result(10))
    await probe.measure('fast')
    expect(write).not.toHaveBeenCalled()
    expect(probe.results.value.fast.latencyMs).toBe(10)
    request.mockRejectedValue(new Error('管理接口失败'))
    await probe.measure()
    expect(probe.results.value.fast.error).toBe('管理接口失败')
    expect(probe.results.value.fast.reachable).toBe(false)
    expect(urls.value).toEqual(['slow', 'disabled', 'fast', 'failed'])
    expect(probe.notice.value).toContain('所有地址均测速失败')
    expect(write).not.toHaveBeenCalled()
  })

  it.each(['address', 'proxy', 'httpVersion', 'disable', 'dispose'] as const)('%s 变化取消测速并丢弃迟到结果', async change => {
    const { form, urls, write, probe, scope } = setup(['old'])
    let resolve!: (value: URLProbeResult) => void
    let signal!: AbortSignal
    request.mockImplementation((_path, options) => {
      signal = options!.signal!
      return new Promise<URLProbeResult>(done => { resolve = done })
    })
    const measuring = probe.measure()
    if (change === 'address') urls.value = ['new']
    if (change === 'proxy') form.proxyMode = 'inherit'
    if (change === 'httpVersion') form.httpVersion = 'http2'
    if (change === 'disable') form.disabledBaseUrls.push('old')
    if (change === 'dispose') scope.stop()
    expect(signal.aborted).toBe(true)
    resolve(result(1))
    await measuring
    expect(probe.results.value).toEqual({})
    expect(probe.running.value).toBe(false)
    expect(write).not.toHaveBeenCalled()
  })
})
