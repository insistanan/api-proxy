import type { Ref } from 'vue'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { runWithBusy } from '@/shared/composables/runWithBusy'

/** 在认证会话内执行写操作：忙碌时忽略重复触发，会话切换后不再应用成功回调或展示错误。 */
export function useAuthAction(busy: Ref<boolean>, error: Ref<string>) {
  const auth = useAuthStore()
  return async (action: () => Promise<unknown>, onSuccess?: () => void | Promise<void>) => {
    if (busy.value) return
    error.value = ''
    const generation = auth.generation
    return runWithBusy(
      busy,
      async () => {
        await action()
        if (generation === auth.generation) await onSuccess?.()
      },
      cause => {
        if (generation === auth.generation) error.value = apiErrorText(cause)
      }
    )
  }
}
