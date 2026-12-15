// useChannelActions 编排渠道页及全局渠道弹窗的业务操作。
// 已保存的渠道数据由 channelStore 管理，修改也通过 store 提交。
// committed 错误表示配置已提交，但后续处理失败；此处统一提示用户刷新
// 并查看实际状态，不自动重试，避免重复提交（R3）。
import { useChannelStore } from '@/features/channels/stores/channel'
import { useDialogStore } from '@/features/channels/stores/dialog'
import { ApiError } from '@/shared/services/http'
import type { ApiTab, Channel } from '@/types'
import type { ToastType } from '@/shared/composables/useToast'
import { useAuthStore } from '@/shared/stores/auth'

type ToastFn = (message: string, type: ToastType) => void
type ChannelSaveResult = { message: string; quickAddMessage?: string; warning?: string }

export function useChannelActions(notify: ToastFn) {
  const channelStore = useChannelStore()
  const dialogStore = useDialogStore()
  const authStore = useAuthStore()
  const handleAuthError = (error: unknown) => {
    if (error instanceof Error && error.message.includes('认证失败')) {
      authStore.setAuthError('访问密钥无效或已过期，请重新输入')
    } else {
      notify(`操作失败: ${error instanceof Error ? error.message : '未知错误'}`, 'error')
    }
  }

  // 公用图片理解池跨协议共享。
  const refreshVisionChannelPool = async () => {
    try {
      await channelStore.refreshVisionChannels()
    } catch (error) {
      handleAuthError(error)
    }
  }

  const reportError = (error: unknown, onAuthError?: (error: unknown) => void) => {
    if (onAuthError) onAuthError(error)
    else notify(error instanceof Error ? error.message : '渠道操作失败', 'error')
  }

  // 写操作已提交，刷新失败只能影响显示，不能被包装成写入失败诱导重试。
  const refreshAfterMutation = async (tab: ApiTab, onAuthError?: (error: unknown) => void) => {
    try {
      await channelStore.refreshChannels(tab)
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) onAuthError?.(error)
      notify(
        `变更已写入，但刷新渠道失败: ${error instanceof Error ? error.message : '未知错误'}。请刷新查看实际状态`,
        'warning'
      )
    }
  }

  const refreshChannels = async (onAuthError: (error: unknown) => void): Promise<void> => {
    try {
      await channelStore.refreshChannels()
    } catch (error) {
      onAuthError(error)
    }
  }

  async function mutate(
    state: 'isSavingChannel' | 'isDeletingChannel',
    tab: ApiTab,
    action: () => Promise<ChannelSaveResult>,
    committedLabel: string,
    onCommitted: () => void,
    onAuthError?: (error: unknown) => void
  ) {
    if (channelStore.isSavingChannel || channelStore.isDeletingChannel) return
    const generation = authStore.generation
    channelStore[state] = true
    try {
      try {
        const result = await action()
        if (generation !== authStore.generation) return
        notify(result.message, 'success')
        if (result.quickAddMessage) notify(result.quickAddMessage, 'info')
        if (result.warning) notify(result.warning, 'warning')
      } catch (error) {
        if (generation !== authStore.generation) return
        if (!(error instanceof ApiError && error.committed)) {
          reportError(error, onAuthError)
          return
        }
        notify(`${error.message}（${committedLabel}已写入，请刷新查看实际状态，请勿重复提交）`, 'warning')
      }
      onCommitted()
      await refreshAfterMutation(tab, onAuthError)
    } finally {
      if (generation === authStore.generation) channelStore[state] = false
    }
  }

  const saveChannel = async (
    channel: Omit<Channel, 'id' | 'index' | 'latency'>,
    options?: { isQuickAdd?: boolean },
    onAuthError?: (error: unknown) => void
  ): Promise<void> => {
    const tab = dialogStore.channelType
    const editingIndex = dialogStore.editingChannel?.index ?? null
    const expectedChannelId = dialogStore.editingChannel?.id
    return mutate(
      'isSavingChannel',
      tab,
      () => channelStore.saveChannel(channel, editingIndex, { ...options, expectedChannelId }, tab),
      '变更',
      dialogStore.closeAddChannelModal,
      onAuthError
    )
  }

  const deleteChannel = async (
    channelId: number,
    expectedId: string,
    onAuthError?: (error: unknown) => void,
    tab: ApiTab = channelStore.activeTab
  ): Promise<void> =>
    mutate(
      'isDeletingChannel',
      tab,
      () => channelStore.deleteChannel(channelId, expectedId, tab),
      '删除',
      () => {},
      onAuthError
    )

  const pingChannel = async (channelId: number, tab?: ApiTab): Promise<void> => {
    try {
      const result = await channelStore.pingChannel(channelId, tab)
      if (result.success && tab && tab !== channelStore.activeTab)
        notify(`${tab} 渠道延迟 ${result.latency} ms`, 'info')
    } catch (error) {
      notify(`延迟测试失败: ${error instanceof Error ? error.message : '未知错误'}`, 'error')
    }
  }

  const pingAllChannels = async (): Promise<void> => {
    try {
      await channelStore.pingAllChannels()
    } catch (error) {
      notify(`批量延迟测试失败: ${error instanceof Error ? error.message : '未知错误'}`, 'error')
    }
  }

  return {
    handleAuthError,
    refreshChannels,
    refreshVisionChannelPool,
    saveChannel,
    deleteChannel,
    pingChannel,
    pingAllChannels
  }
}
