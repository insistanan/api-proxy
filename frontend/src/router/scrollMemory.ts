import type { RouteLocationNormalized } from 'vue-router'

const scrollPositions = new Map<string, number>()

let activeRestoreCleanup: (() => void) | null = null

export function scrollKeyForRoute(route: Pick<RouteLocationNormalized, 'path' | 'query'>): string {
  if (route.path === '/settings') {
    const section = route.query?.section
    return typeof section === 'string' && section !== 'appearance' ? `/settings?section=${section}` : route.path
  }
  const tab = route.query?.tab
  if (route.path === '/conversations' && tab === 'gateway') return route.path
  if (typeof tab === 'string' && tab.trim()) {
    return `${route.path}?tab=${tab.trim()}`
  }
  return route.path
}

export function saveScrollPosition(key: string, y?: number): void {
  const value = typeof y === 'number'
    ? y
    : (typeof window !== 'undefined' ? window.scrollY : 0)
  scrollPositions.set(key, Math.max(0, Math.round(value)))
}

export function getSavedScrollPosition(key: string): number | undefined {
  return scrollPositions.get(key)
}

export function clearSavedScrollPosition(key: string): void {
  scrollPositions.delete(key)
}

export function clearAllScrollPositions(): void {
  cancelPendingScrollRestore()
  scrollPositions.clear()
}

export function cancelPendingScrollRestore(): void {
  if (activeRestoreCleanup) {
    activeRestoreCleanup()
    activeRestoreCleanup = null
  }
}

export function scrollToTopSmooth(key?: string): void {
  cancelPendingScrollRestore()
  if (key) {
    scrollPositions.set(key, 0)
  }
  if (typeof window === 'undefined') return
  const prefersReduced = typeof window.matchMedia === 'function'
    && window.matchMedia('(prefers-reduced-motion: reduce)').matches
  window.scrollTo({ top: 0, behavior: prefersReduced ? 'instant' : 'smooth' })
}

/**
 * 恢复指定路由的滚动位置。异步数据撑高页面期间通过 ResizeObserver 补滚；
 * 一旦用户主动滚轮/触控/键盘翻页或到达目标高度/超时，立即停止恢复。
 */
export function scheduleScrollRestore(key: string, fallbackTop = 0): void {
  cancelPendingScrollRestore()
  if (typeof window === 'undefined' || typeof document === 'undefined') return

  const saved = scrollPositions.get(key)
  const targetY = saved ?? fallbackTop

  if (targetY <= 0) {
    window.scrollTo({ top: 0, behavior: 'instant' })
    return
  }

  let finished = false
  let rafId = 0
  let timeoutId: ReturnType<typeof setTimeout> | null = null
  let observer: ResizeObserver | null = null

  const stop = () => {
    if (finished) return
    finished = true
    if (rafId) cancelAnimationFrame(rafId)
    if (timeoutId !== null) clearTimeout(timeoutId)
    observer?.disconnect()
    window.removeEventListener('wheel', stop)
    window.removeEventListener('touchstart', stop)
    window.removeEventListener('pointerdown', stop)
    window.removeEventListener('keydown', onKeyDown)
    if (activeRestoreCleanup === stop) {
      activeRestoreCleanup = null
    }
  }

  const onKeyDown = (event: KeyboardEvent) => {
    if (['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '].includes(event.key)) {
      stop()
    }
  }

  const attemptScroll = () => {
    if (finished) return
    window.scrollTo({ top: targetY, behavior: 'instant' })
    const maxScrollable = Math.max(0, document.documentElement.scrollHeight - window.innerHeight)
    if (maxScrollable >= targetY - 2 && Math.abs(window.scrollY - targetY) <= 4) {
      stop()
    }
  }

  activeRestoreCleanup = stop
  window.addEventListener('wheel', stop, { passive: true })
  window.addEventListener('touchstart', stop, { passive: true })
  window.addEventListener('pointerdown', stop, { passive: true })
  window.addEventListener('keydown', onKeyDown, { passive: true })

  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(() => {
      attemptScroll()
    })
    const main = document.getElementById('main-content') ?? document.body
    if (main) observer.observe(main)
  }

  rafId = requestAnimationFrame(() => {
    attemptScroll()
    if (!finished) {
      rafId = requestAnimationFrame(attemptScroll)
    }
  })

  timeoutId = setTimeout(stop, 2500)
}
