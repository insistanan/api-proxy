import type { InjectionKey } from 'vue'

export const menuKey: InjectionKey<boolean> = Symbol('menu')
export const dialogContextKey: InjectionKey<boolean> = Symbol('dialog-context')

const menuClosers = new Set<() => void>()
let activeModalCount = 0

export function registerMenuCloser(close: () => void): () => void {
  menuClosers.add(close)
  return () => {
    menuClosers.delete(close)
  }
}

export function closeAllMenus(except?: () => void): void {
  for (const close of Array.from(menuClosers)) {
    if (close !== except) close()
  }
}

export function enterModal(): void {
  activeModalCount++
  closeAllMenus()
}

export function leaveModal(): void {
  activeModalCount = Math.max(0, activeModalCount - 1)
}

export function hasActiveModal(): boolean {
  return activeModalCount > 0
}
