// useClientSettingsSave 收敛 clients 设置视图（Claude Code / GPT / DSH）共用的保存收尾状态机。
// committed 错误表示配置已落盘但收尾失败：提示刷新核对、保留草稿基线并锁定编辑区，
// 不自动重试（与 useChannelActions 的提交边界约定一致）。
import { ref } from 'vue'
import { ApiError, apiErrorText } from '@/shared/services/http'
import type { ToastType } from '@/shared/composables/useToast'

type ToastFn = (message: string, type: ToastType) => void

// 已落盘但刷新核对未完成时的告警文案，视图模板共用唯一出处。
export const clientSettingsReloadNotice = '配置已写入，请点击刷新核对；刷新成功后才能继续编辑或保存。'

export function useClientSettingsSave(markSaved: () => void, notify: ToastFn) {
  const reloadRequired = ref(false)

  // 保存失败统一出口：committed 时锁定编辑区并保留草稿基线；返回是否已提交，
  // 调用方据其决定是否重读实际状态。
  const reportSaveError = (saveError: unknown): boolean => {
    const committed = saveError instanceof ApiError && saveError.committed === true
    if (committed) {
      reloadRequired.value = true
      markSaved()
    }
    notify(apiErrorText(saveError), committed ? 'warning' : 'error')
    return committed
  }

  // 刷新成功：解除编辑区锁定。
  const confirmReloaded = () => {
    reloadRequired.value = false
  }

  // 保存后的重新读取失败：保持锁定，等待手动刷新核对。
  const requireReload = () => {
    reloadRequired.value = true
  }

  return { reloadRequired, reportSaveError, confirmReloaded, requireReload }
}
