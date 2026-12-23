import { ref, type ComputedRef, type Ref } from 'vue'
import { requiresSettingsReload, settingsApi } from '@/api/settings'
import type { ConfigImportResult } from '@/types'
import type { ConfirmRequest } from '@/shared/composables/useConfirm'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { downloadBlob } from '@/shared/utils/download'
import type { SettingsNotice } from '@/features/settings/composables/types'

export function useConfigTransfer(
  saving: Ref<boolean>,
  reloadRequired: Ref<boolean>,
  dirtyNames: ComputedRef<string[]>,
  askConfirm: (request: ConfirmRequest) => void,
  onImported: (result: ConfigImportResult) => Promise<{ refreshed: boolean }>
) {
  const exporting = ref(false)
  const importing = ref(false)
  const notice = ref<SettingsNotice>(null)
  const fileInput = ref<HTMLInputElement>()

  async function downloadConfig() {
    if (exporting.value || importing.value) return
    exporting.value = true
    notice.value = null
    try {
      const blob = await settingsApi.exportConfig()
      const fileName = blob.type === 'application/json' ? 'config.json' : 'api-proxy-config.zip'
      downloadBlob(fileName, blob)
      notice.value = { type: 'success', message: `已发起浏览器下载（${fileName}）。` }
    } catch {
      notice.value = { type: 'error', message: '配置下载失败，请检查服务连接与浏览器下载权限后重试。' }
    } finally {
      exporting.value = false
    }
  }

  const importBlocked = () => importing.value || exporting.value || saving.value || reloadRequired.value

  function triggerImport() {
    if (importBlocked()) return
    notice.value = null
    fileInput.value?.click()
  }

  function handleFileSelected() {
    const input = fileInput.value
    const file = input?.files?.[0]
    if (input) input.value = ''
    if (!file) return
    const dirtyHint = dirtyNames.value.length
      ? `\n当前页面以下分类有未保存草稿，导入后将被新配置覆盖：${dirtyNames.value.join('、')}`
      : ''
    askConfirm({
      title: '确认导入配置？',
      message: `即将导入「${file.name}」并立即覆盖网关运行中的配置（包括渠道、分组与持久化设置），旧配置会自动备份到 .config/backups/。${dirtyHint}`,
      confirmText: '确认导入并生效',
      confirmColor: 'warning',
      action: () => runImport(file)
    })
  }

  async function runImport(file: File) {
    if (importBlocked()) return
    importing.value = true
    notice.value = null
    try {
      const result = await settingsApi.importConfig(file)
      if (!result?.settings || !result.contentSafetyRevision || !Array.isArray(result.importedFiles)) {
        throw new ApiError('未收到完整的导入结果', 200, undefined, 'INVALID_RESPONSE')
      }
      const { refreshed } = await onImported(result)
      const filesText = result.importedFiles.length ? `（已载入：${result.importedFiles.join('、')}）` : ''
      if (!refreshed) {
        reloadRequired.value = true
        notice.value = {
          type: 'warning',
          message: `配置已导入并立即生效${filesText}，但部分分类刷新失败，请点击上方「重新加载」核对。`
        }
        return
      }
      notice.value = {
        type: 'success',
        message: `配置已导入并立即生效，无需重启。${filesText}`
      }
    } catch (cause) {
      if (requiresSettingsReload(cause) || !(cause instanceof ApiError)) {
        reloadRequired.value = true
        const result =
          cause instanceof ApiError && cause.committed
            ? `配置已写入，但收尾失败：${cause.message}`
            : `未能确认配置导入结果：${apiErrorText(cause)}`
        notice.value = {
          type: 'warning',
          message: `${result}。请点击上方「重新加载」核对当前状态。`
        }
        return
      }
      notice.value = { type: 'error', message: `配置导入失败：${apiErrorText(cause)}` }
    } finally {
      importing.value = false
    }
  }

  return {
    saving,
    exporting,
    importing,
    notice,
    fileInput,
    downloadConfig,
    triggerImport,
    handleFileSelected
  }
}
