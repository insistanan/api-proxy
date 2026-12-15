// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { downloadBlob } from '@/shared/utils/download'

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('浏览器文件下载', () => {
  it('使用原文件名下载并在浏览器取得链接后释放资源', () => {
    vi.useFakeTimers()
    const createObjectURL = vi.fn(() => 'blob:download'),
      revokeObjectURL = vi.fn()
    vi.stubGlobal('URL', { createObjectURL, revokeObjectURL })
    let filename = '',
      attached = false
    vi.spyOn(Object.getPrototypeOf(document.createElement('a')), 'click').mockImplementation(function (this: {
      download: string
      isConnected: boolean
    }) {
      filename = this.download
      attached = this.isConnected
    })
    const blob = new Blob(['正文'])
    downloadBlob('提示词.json', blob)
    expect(createObjectURL).toHaveBeenCalledWith(blob)
    expect(filename).toBe('提示词.json')
    expect(attached).toBe(true)
    expect(document.querySelector('a[download]')).toBeNull()
    expect(revokeObjectURL).not.toHaveBeenCalled()
    vi.runAllTimers()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:download')
  })
  it('点击失败时抛出错误且仍清理链接和对象 URL', () => {
    vi.useFakeTimers()
    const revokeObjectURL = vi.fn()
    vi.stubGlobal('URL', { createObjectURL: () => 'blob:failed', revokeObjectURL })
    vi.spyOn(Object.getPrototypeOf(document.createElement('a')), 'click').mockImplementation(() => {
      throw new Error('下载被拒绝')
    })
    expect(() => downloadBlob('test.json', new Blob(['test']))).toThrow('下载被拒绝')
    expect(document.querySelector('a[download]')).toBeNull()
    vi.runAllTimers()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:failed')
  })
})
