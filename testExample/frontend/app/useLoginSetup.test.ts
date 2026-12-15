// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useLoginSetup } from '@/app/useLoginSetup'
import { useAuthStore } from '@/shared/stores/auth'

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('首次设置控制台密码', () => {
  it('发现旧配置后使用原密钥验证，成功后返回新密码供登录', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response('{"setupRequired":true,"accessKeyRequired":false,"loginKeyRequired":true}'))
      .mockResolvedValueOnce(new Response('{"configured":true}'))
    vi.stubGlobal('fetch', fetch)
    const setup = useLoginSetup()
    await setup.refreshStatus()
    expect(setup.setupRequired.value).toBe(true)
    setup.newLoginKey.value = setup.confirmLoginKey.value = 'new-console-password'
    await expect(setup.setup('old-proxy-key')).resolves.toBe('new-console-password')
    expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
      accessKey: 'old-proxy-key',
      loginKey: 'new-console-password'
    })
    expect(setup.setupRequired.value).toBe(false)
    expect(setup.newLoginKey.value).toBe('')
    expect(setup.confirmLoginKey.value).toBe('')
  })

  it.each([
    ['short', 'short', '12 至 256'],
    ['old-proxy-password', 'old-proxy-password', '不能与代理'],
    ['new-console-password', 'different-password', '不一致']
  ])('输入错误时不发送写入请求 %#', async (key, confirmation, error) => {
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    const setup = useLoginSetup()
    setup.newLoginKey.value = key
    setup.confirmLoginKey.value = confirmation
    await expect(setup.setup('old-proxy-password')).resolves.toBeNull()
    expect(fetch).not.toHaveBeenCalled()
    expect(useAuthStore().authError).toContain(error)
  })

  it('写入失败时保留表单和初始化状态，允许修复权限后重试', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('{"error":"保存失败"}', { status: 500 })))
    const setup = useLoginSetup()
    setup.setupRequired.value = true
    setup.newLoginKey.value = setup.confirmLoginKey.value = 'new-console-password'
    await expect(setup.setup('old-proxy-key')).rejects.toThrow('保存失败')
    expect(setup.setupRequired.value).toBe(true)
    expect(setup.newLoginKey.value).toBe('new-console-password')
  })

  it('写入已提交的错误切换到登录，不能重复初始化', async () => {
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValueOnce(new Response('{"error":"同步失败","committed":true}', { status: 500 }))
        .mockResolvedValueOnce(
          new Response('{"setupRequired":false,"accessKeyRequired":false,"loginKeyRequired":false}')
        )
    )
    const setup = useLoginSetup()
    setup.setupRequired.value = true
    setup.newLoginKey.value = setup.confirmLoginKey.value = 'new-console-password'
    await expect(setup.setup('old-proxy-key')).rejects.toThrow('密码已写入')
    expect(setup.setupRequired.value).toBe(false)
    expect(setup.newLoginKey.value).toBe('')
  })
})

describe('全新配置与部分配置', () => {
  it('同时提交新代理密钥与两次确认的浏览器密码', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response('{"setupRequired":true,"accessKeyRequired":true,"loginKeyRequired":true}'))
      .mockResolvedValueOnce(new Response('{"configured":true}'))
    vi.stubGlobal('fetch', fetch)
    const setup = useLoginSetup()
    await setup.refreshStatus()
    expect(setup.accessKeyRequired.value).toBe(true)
    setup.newLoginKey.value = setup.confirmLoginKey.value = 'new-console-password'
    await expect(setup.setup('new-proxy-key')).resolves.toBe('new-console-password')
    expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
      accessKey: 'new-proxy-key',
      loginKey: 'new-console-password'
    })
    expect(setup.accessKeyRequired.value).toBe(false)
  })

  it('只缺代理密钥时验证已有浏览器密码，无需重复确认', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response('{"setupRequired":true,"accessKeyRequired":true,"loginKeyRequired":false}'))
      .mockResolvedValueOnce(new Response('{"configured":true}'))
    vi.stubGlobal('fetch', fetch)
    const setup = useLoginSetup()
    await setup.refreshStatus()
    setup.newLoginKey.value = 'existing-console-password'
    await expect(setup.setup('new-proxy-key')).resolves.toBe('existing-console-password')
    expect(setup.loginKeyRequired.value).toBe(false)
  })

  it.each(['', ' trailing-space ', 'line\nbreak'])('无效新代理密钥不发送初始化请求 %#', async access => {
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    const setup = useLoginSetup()
    setup.accessKeyRequired.value = true
    setup.newLoginKey.value = setup.confirmLoginKey.value = 'new-console-password'
    await expect(setup.setup(access)).resolves.toBeNull()
    expect(fetch).not.toHaveBeenCalled()
  })

  it('拒绝缺少缺失项信息的状态响应', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('{"setupRequired":true}')))
    await expect(useLoginSetup().refreshStatus()).rejects.toThrow('无效数据')
  })
})
