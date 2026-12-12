import { onScopeDispose } from 'vue'

export function useDebouncedAction(action: () => void | Promise<void>, delay: number) {
  let timer: ReturnType<typeof setTimeout> | undefined
  const cancel = () => {
    if (timer !== undefined) clearTimeout(timer)
    timer = undefined
  }
  const schedule = () => {
    cancel()
    timer = setTimeout(() => {
      timer = undefined
      void action()
    }, delay)
  }
  onScopeDispose(cancel, true)
  return {
    schedule,
    cancel,
    pending: () => timer !== undefined
  }
}
