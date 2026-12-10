import type { Ref } from 'vue'

// 操作的互斥条件和错误展示留给调用方；无论成功、失败还是错误处理抛出，都释放 busy。
export async function runWithBusy<T>(
  busy: Ref<boolean>,
  action: () => Promise<T>,
  onError: (error: unknown) => void | Promise<void>
): Promise<T | undefined> {
  busy.value = true
  try {
    return await action()
  } catch (error) {
    await onError(error)
  } finally {
    busy.value = false
  }
}
