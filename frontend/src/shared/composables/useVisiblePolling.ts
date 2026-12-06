import { onBeforeUnmount, onMounted } from 'vue'

/**
 * 页面可见时按间隔轮询：隐藏时暂停并调用 pause，重新可见后立即再取一次，卸载后停止。
 * run 必须自行处理错误；delay 在每次完成后重新计算下一次间隔（毫秒）。
 */
export function useVisiblePolling(run: () => Promise<void>, delay: () => number, pause: () => void) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let disposed = false
  let generation = 0

  async function tick(current = generation) {
    if (disposed || document.hidden || current !== generation) return
    try {
      await run()
    } finally {
      if (!disposed && !document.hidden && current === generation) timer = setTimeout(() => void tick(current), delay())
    }
  }

  function onVisibilityChange() {
    generation++
    clearTimeout(timer)
    if (document.hidden) pause()
    else void tick()
  }

  onMounted(() => {
    void tick()
    document.addEventListener('visibilitychange', onVisibilityChange)
  })
  onBeforeUnmount(() => {
    disposed = true
    clearTimeout(timer)
    pause()
    document.removeEventListener('visibilitychange', onVisibilityChange)
  })
}
