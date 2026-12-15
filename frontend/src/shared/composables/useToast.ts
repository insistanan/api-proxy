import { ref } from 'vue'
import { useNotificationStore, type NotificationLevel } from '@/shared/stores/notifications'

export type ToastType = 'success' | 'error' | 'warning' | 'info'

interface Toast {
  id: number
  message: string
  type: ToastType
  show: boolean
}

export const toastIcons: Record<ToastType, string> = {
  success: 'mdi-check-circle',
  error: 'mdi-alert-circle',
  warning: 'mdi-alert',
  info: 'mdi-information'
}

const TOAST_DURATION_MS = 3000
const toasts = ref<Toast[]>([])
let toastId = 0

/** 全局单例消息队列：App.vue 负责渲染，任意页面和 composable 都可以推送。 */
export function useToast() {
  const showToast = (
    message: string,
    type: ToastType = 'info',
    options: { details?: string; source?: string; key?: string; level?: 'reminder' | NotificationLevel } = {}
  ) => {
    if (options.level && options.level !== 'reminder') {
      useNotificationStore().addMessage(options.details ? `${message}\n${options.details}` : message, type, {
        source: options.source,
        key: options.key,
        level: options.level
      })
    }
    const id = ++toastId
    toasts.value.push({ id, message, type, show: true })
    setTimeout(
      () => {
        toasts.value = toasts.value.filter(toast => toast.id !== id)
      },
      type === 'error' || type === 'warning' ? TOAST_DURATION_MS * 2 : TOAST_DURATION_MS
    )
  }

  const clearToasts = () => {
    toasts.value = []
  }
  return { toasts, showToast, clearToasts, TOAST_DURATION_MS }
}
