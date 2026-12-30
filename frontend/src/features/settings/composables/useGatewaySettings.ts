import { apiErrorText } from '@/shared/services/http'
import { computed, ref, type Ref } from 'vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import type { GatewaySettings } from '@/types'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'
import { useLogsStore } from '@/features/observability'

export function useGatewaySettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const logs = useLogsStore()
  const gatewayFormRef = ref()
  const gateway = ref<GatewaySettings | null>(null)
  const baseline = ref<GatewaySettings | null>(null)
  const gatewayNotice = ref<Notice>(null)
  const { dirty: gatewayDirty, markSaved } = useDraftSnapshot(() => gateway.value)
  const gatewayNumberFields: Array<{
    key:
      | 'requestTimeout'
      | 'responseHeaderTimeout'
      | 'highReasoningHeaderTimeout'
      | 'streamIdleTimeout'
      | 'streamContentIdleTimeout'
      | 'maxRequestBodySizeMB'
      | 'historyCacheMB'
    label: string
    min: number
    max: number
    /** 允许 0 作为特殊语义（如历史缓存预算的"不缓存"） */
    allowZero?: boolean
    /** 0 的含义，用于校验提示 */
    zeroMeaning?: string
  }> = [
    { key: 'requestTimeout', label: '非流式请求整体超时（毫秒）', min: 1, max: 86400000 },
    { key: 'responseHeaderTimeout', label: '普通等待响应头超时（秒）', min: 30, max: 300 },
    {
      key: 'highReasoningHeaderTimeout',
      label: '高强度推理等待响应头超时（秒）',
      min: 30,
      max: 900,
      allowZero: true,
      zeroMeaning: '沿用普通值'
    },
    { key: 'streamIdleTimeout', label: '流式空闲超时（秒）', min: 30, max: 3600 },
    { key: 'streamContentIdleTimeout', label: '正文输出空闲超时（秒，不超过流式空闲超时）', min: 30, max: 3600 },
    { key: 'maxRequestBodySizeMB', label: '请求体最大大小（MB）', min: 1, max: 1024 },
    {
      key: 'historyCacheMB',
      label: 'Responses 历史缓存预算（MiB，0 为不缓存）',
      min: 4,
      max: 1024,
      allowZero: true,
      zeroMeaning: '不缓存'
    }
  ]
  const integerRangeRule = (min: number, max: number) => (value: unknown) => {
    const number = Number(value)
    return (
      (value !== '' && value !== null && Number.isInteger(number) && number >= min && number <= max) ||
      `请输入 ${min} 至 ${max} 之间的整数`
    )
  }
  const zeroOrRangeRule =
    (min: number, max: number, zeroMeaning = '关闭') =>
    (value: unknown) => {
      return (
        value === 0 ||
        value === '0' ||
        integerRangeRule(min, max)(value) === true ||
        `请输入 0（${zeroMeaning}）或 ${min} 至 ${max} 之间的整数`
      )
    }
  const notAboveStreamIdleRule = (value: unknown) =>
    Number(value) <= Number(gateway.value?.streamIdleTimeout) || '不能超过流式空闲超时'
  const fieldRule = (field: (typeof gatewayNumberFields)[number]) => {
    const rangeRule = field.allowZero
      ? zeroOrRangeRule(field.min, field.max, field.zeroMeaning)
      : integerRangeRule(field.min, field.max)
    if (field.key !== 'streamContentIdleTimeout') return rangeRule
    // 后端要求正文超时不超过流式空闲超时，保存前联动校验。
    return (value: unknown) => {
      const result = rangeRule(value)
      return result === true ? notAboveStreamIdleRule(value) : result
    }
  }
  const nonEmptyHeaderRule = (value: string) =>
    (!!value.trim() && !value.includes('\r') && !value.includes('\n') && !value.includes('\0')) ||
    '不能为空或包含控制字符'
  const logBudgetRule = (value: unknown) =>
    (value !== '' && value !== null && (Number(value) === 0 || integerRangeRule(64, 1048576)(value) === true)) ||
    '请输入 0 或 64 至 1048576 之间的整数'

  function applySaved(saved: GatewaySettings) {
    baseline.value = { ...saved }
    gateway.value = saved
    markSaved()
  }

  const changed = (keys: (keyof GatewaySettings)[]) =>
    computed(() => keys.some(key => gateway.value?.[key] !== baseline.value?.[key]))

  const saveGatewaySettings = settingsSaver(
    saving,
    reloadRequired,
    gatewayNotice
  )(async () => {
    const current = gateway.value
    if (!current) {
      gatewayNotice.value = { type: 'error', message: '请求与日志设置尚未加载' }
      return
    }
    const { valid } = await gatewayFormRef.value.validate()
    if (!valid) {
      gatewayNotice.value = { type: 'error', message: '请检查请求与连接或日志存储中标记的字段。' }
      return
    }
    applySaved(await updateSettingsSection('gateway', { ...current }, '请求与日志'))
    gatewayNotice.value = { type: 'success', message: '设置已保存' }
    void logs.loadStorageStatus().catch(error => {
      gatewayNotice.value = { type: 'warning', message: '设置已保存，但日志状态刷新失败：' + apiErrorText(error) }
    })
  })

  return {
    applySaved,
    gatewayFormRef,
    gateway,
    gatewayNotice,
    gatewayDirty,
    requestDirty: changed([...gatewayNumberFields.map(field => field.key), 'enableCORS', 'corsOrigin']),
    storageDirty: changed(['logBodyLimitKB', 'logRetentionDays', 'logBudgetMB', 'metricsRetentionDays']),
    gatewayNumberFields,
    integerRangeRule,
    fieldRule,
    logBudgetRule,
    nonEmptyHeaderRule,
    saveGatewaySettings,
    saving
  }
}
