import { watch, type Ref } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'

// 普通筛选只存于当前视图，AI 结果内可以继续缩小范围。
export function useSearchReturn(ids: Ref<string[] | null>, enter: () => () => void) {
  const auth = useAuthStore()
  const generation = auth.generation
  let restore: (() => void) | undefined
  watch(
    ids,
    value => {
      if (generation !== auth.generation) {
        restore = undefined
      } else if (value !== null) {
        restore ??= enter()
      } else {
        restore?.()
        restore = undefined
      }
    },
    { flush: 'sync' }
  )
}
