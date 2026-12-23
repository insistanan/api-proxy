import { afterEach, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { requiresSettingsReload, settingsApi } from '@/api/settings'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'
import type { SettingsNotice } from '@/features/settings/composables/types'
import { ApiError, apiErrorText } from '@/shared/services/http'
import type { AppSettings } from '@/types'

const network = { upstreamProxyUrl: 'http://proxy.example', upstreamProxyEnabled: true }

afterEach(() => {
  vi.restoreAllMocks()
})

it('保存成功时清除旧提示并由提交逻辑写入成功状态', async () => {
  const saving = ref(false)
  const reloadRequired = ref(false)
  const notice = ref<SettingsNotice>({ type: 'error', message: '旧错误' })
  const submit = vi.fn(async () => {
    expect(notice.value).toBeNull()
    expect(saving.value).toBe(true)
    notice.value = { type: 'success', message: '设置已保存' }
  })
  await settingsSaver(saving, reloadRequired, notice)(submit)()
  expect(saving.value).toBe(false)
  expect(reloadRequired.value).toBe(false)
  expect(notice.value).toEqual({ type: 'success', message: '设置已保存' })
})

it.each(['saving', 'reload', 'blocked'])('处于 %s 状态时阻止重复提交并保留当前提示', async state => {
  const saving = ref(state === 'saving')
  const reloadRequired = ref(state === 'reload')
  const notice = ref<SettingsNotice>({ type: 'success', message: '已保存' })
  const submit = vi.fn(async () => {})
  await settingsSaver(saving, reloadRequired, notice)(submit, () => state === 'blocked')()
  expect(submit).not.toHaveBeenCalled()
  expect(notice.value).toEqual({ type: 'success', message: '已保存' })
})

it.each([
  ['409 修订冲突', new ApiError('设置已在其他页面更新', 409), true, 'warning'],
  [
    '已提交但收尾失败',
    new ApiError('清理旧文件失败', 500, { detail: '权限不足' }, 'CONFIG_COMMITTED', true),
    true,
    'warning'
  ],
  ['成功响应无效', new ApiError('服务端未返回生效值', 200, undefined, 'INVALID_RESPONSE'), true, 'warning'],
  ['连接中断', new TypeError('网络不可用'), true, 'warning'],
  ['明确拒绝', new ApiError('参数无效', 400), false, 'error']
] as const)('保存结果为%s时按提交状态决定是否要求重读', async (_label, error, needReload, noticeType) => {
  const saving = ref(false)
  const reloadRequired = ref(false)
  const notice = ref<SettingsNotice>(null)
  const submit = vi.fn().mockRejectedValueOnce(error)
  const save = settingsSaver(saving, reloadRequired, notice)(submit)
  await save()
  expect(submit).toHaveBeenCalledOnce()
  expect(saving.value).toBe(false)
  expect(reloadRequired.value).toBe(needReload)
  expect(notice.value?.type).toBe(noticeType)
  expect(notice.value?.message).not.toBe('')
  if (needReload) {
    await save()
    expect(submit).toHaveBeenCalledOnce()
  }
})

it('已提交错误在提示中保留明细和禁止重复提交的说明', async () => {
  const saving = ref(false)
  const reloadRequired = ref(false)
  const notice = ref<SettingsNotice>(null)
  const error = new ApiError('清理旧文件失败', 500, { detail: '权限不足' }, 'CONFIG_COMMITTED', true)
  const submit = vi.fn().mockRejectedValueOnce(error)
  await settingsSaver(saving, reloadRequired, notice)(submit)()
  expect(reloadRequired.value).toBe(true)
  expect(notice.value?.message).toContain('清理旧文件失败：权限不足')
  expect(notice.value?.message).toContain('请勿重复提交')
  expect(apiErrorText(error)).toBe(notice.value?.message)
})

it('committedType 选项控制需要重读时的提示类型', async () => {
  const saving = ref(false)
  const reloadRequired = ref(false)
  const notice = ref<SettingsNotice>(null)
  const submit = vi.fn().mockRejectedValueOnce(new ApiError('设置已在其他页面更新', 409))
  await settingsSaver(saving, reloadRequired, notice, { committedType: 'error' })(submit)()
  expect(reloadRequired.value).toBe(true)
  expect(notice.value?.type).toBe('error')
})

it('非标准错误使用 unknownErrorText 作为回退提示且不要求重读', async () => {
  const saving = ref(false)
  const reloadRequired = ref(false)
  const notice = ref<SettingsNotice>(null)
  const submit = vi.fn(async () => {
    throw '未知故障'
  })
  await settingsSaver(saving, reloadRequired, notice, { unknownErrorText: '请刷新后重试' })(submit)()
  expect(reloadRequired.value).toBe(false)
  expect(notice.value).toEqual({ type: 'error', message: '请刷新后重试' })
})

it('updateSettingsSection 只提交目标分类并返回服务端生效值', async () => {
  const update = vi.spyOn(settingsApi, 'updateSettings').mockResolvedValue({ network } as AppSettings)
  await expect(updateSettingsSection('network', network, '网络设置')).resolves.toEqual(network)
  expect(update).toHaveBeenCalledWith({ network })
})

it.each([
  ['空响应', {}],
  ['缺少目标分类', { network: undefined }]
] as const)('成功响应为%s时标记已提交并要求重读', async (_label, response) => {
  vi.spyOn(settingsApi, 'updateSettings').mockResolvedValue(response as AppSettings)
  const error = await updateSettingsSection('network', network, '网络设置').catch(caught => caught)
  expect(error).toBeInstanceOf(ApiError)
  expect(error).toMatchObject({ status: 200, code: 'INVALID_RESPONSE', committed: true })
  expect(requiresSettingsReload(error)).toBe(true)
  expect(apiErrorText(error)).toContain('已写入')
})

it('缺少已保存分类时阻止重复提交直到重读', async () => {
  const saving = ref(false)
  const reloadRequired = ref(false)
  const notice = ref<SettingsNotice>(null)
  vi.spyOn(settingsApi, 'updateSettings').mockResolvedValue({} as AppSettings)
  const submit = vi.fn(async () => {
    await updateSettingsSection('network', network, '网络设置')
  })
  const save = settingsSaver(saving, reloadRequired, notice)(submit)
  await save()
  expect(reloadRequired.value).toBe(true)
  expect(notice.value?.type).toBe('warning')
  expect(notice.value?.message).toContain('服务端未返回网络设置')
  await save()
  expect(submit).toHaveBeenCalledOnce()
})

it('updateSettingsSection 保留接口失败的原始错误', async () => {
  const conflict = new ApiError('设置修订冲突', 409)
  vi.spyOn(settingsApi, 'updateSettings').mockRejectedValueOnce(conflict)
  await expect(updateSettingsSection('network', network, '网络设置')).rejects.toBe(conflict)
})
