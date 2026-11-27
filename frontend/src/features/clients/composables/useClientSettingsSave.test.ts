// clients 设置视图保存收尾状态机回归：committed 边界保留草稿基线并要求刷新核对。
import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/shared/services/http'
import { useClientSettingsSave } from '@/features/clients/composables/useClientSettingsSave'

const arrange = () => {
  const markSaved = vi.fn()
  const notify = vi.fn()
  return { markSaved, notify, ...useClientSettingsSave(markSaved, notify) }
}

describe('clients 设置保存收尾', () => {
  it('committed 错误锁定编辑区、保留草稿基线并以 warning 提示刷新核对', () => {
    const env = arrange()
    const committed = env.reportSaveError(new ApiError('目录同步失败', 500, undefined, 'config_committed', true))
    expect(committed).toBe(true)
    expect(env.reloadRequired.value).toBe(true)
    expect(env.markSaved).toHaveBeenCalledTimes(1)
    expect(env.notify).toHaveBeenCalledWith(expect.stringContaining('变更已写入'), 'warning')
  })

  it('普通保存失败不锁定编辑区、不更新基线，以 error 提示', () => {
    const env = arrange()
    const committed = env.reportSaveError(new Error('网络中断'))
    expect(committed).toBe(false)
    expect(env.reloadRequired.value).toBe(false)
    expect(env.markSaved).not.toHaveBeenCalled()
    expect(env.notify).toHaveBeenCalledWith('网络中断', 'error')
  })

  it('刷新成功解除锁定，保存后刷新失败重新要求核对', () => {
    const env = arrange()
    env.requireReload()
    expect(env.reloadRequired.value).toBe(true)
    env.confirmReloaded()
    expect(env.reloadRequired.value).toBe(false)
  })
})
