import { onUnmounted, type Ref } from 'vue'

/**
 * 固定间隔自动刷新：当前刷新进行中、页面隐藏或组件卸载时跳过，卸载自动清理定时器。
 * 不自动启动，调用方在自身挂载时机调用 start() 以配合首次加载。
 */
export function useAutoRefresh(refresh: () => Promise<void> | void, isBusy: Ref<boolean>, interval = 2000) {
  let timer: ReturnType<typeof setInterval> | null = null

  const stop = () => {
    if (timer) {
      clearInterval(timer)
      timer = null
    }
  }

  const start = () => {
    stop()
    timer = setInterval(() => {
      if (!isBusy.value && (typeof document === 'undefined' || !document.hidden)) void refresh()
    }, interval)
  }

  onUnmounted(stop)

  return { start, stop }
}
