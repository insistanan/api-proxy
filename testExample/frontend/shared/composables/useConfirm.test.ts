import { describe, expect, it, vi } from 'vitest'
import { useConfirm } from '@/shared/composables/useConfirm'

describe('异步确认操作', () => {
  it('执行期间不会重复调用、取消或替换正在进行的操作', async () => {
    const { askConfirm, dialog, cancelConfirm } = useConfirm()
    let finish!: () => void
    const action = vi.fn(
      () =>
        new Promise<void>(resolve => {
          finish = resolve
        })
    )
    const onCancel = vi.fn()
    askConfirm({ message: '删除当前条目', action, onCancel })
    const result = dialog.value.onConfirm()
    cancelConfirm()
    await dialog.value.onConfirm()
    expect(action).toHaveBeenCalledTimes(1)
    expect(onCancel).not.toHaveBeenCalled()
    expect(dialog.value.loading).toBe(true)
    const rejectReplacement = vi.fn()
    askConfirm({ message: '替换条目', action, onCancel: rejectReplacement })
    expect(rejectReplacement).toHaveBeenCalledOnce()
    finish()
    await result
    expect(dialog.value.modelValue).toBe(false)
    expect(dialog.value.loading).toBe(false)
  })
})
