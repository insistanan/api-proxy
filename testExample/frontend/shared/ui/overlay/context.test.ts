import { describe, expect, it, vi } from 'vitest'
import { enterModal, hasActiveModal, leaveModal, registerMenuCloser } from '@/shared/ui/overlay/context'

describe('overlay context', () => {
  it('模态层打开时关闭已注册菜单并记录模态状态', () => {
    const closeMenu = vi.fn()
    const unregister = registerMenuCloser(closeMenu)
    try {
      expect(hasActiveModal()).toBe(false)
      enterModal()
      expect(hasActiveModal()).toBe(true)
      expect(closeMenu).toHaveBeenCalledTimes(1)
      leaveModal()
      expect(hasActiveModal()).toBe(false)
    } finally {
      unregister()
    }
  })

  it('反注册后不再收到关闭广播', () => {
    const closeMenu = vi.fn()
    const unregister = registerMenuCloser(closeMenu)
    unregister()
    enterModal()
    leaveModal()
    expect(closeMenu).not.toHaveBeenCalled()
  })
})
