import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { effectScope, ref } from 'vue'
import { describe, expect, it } from 'vitest'
import { useSearchReturn } from '@/shared/composables/useSearchReturn'
import { useAuthStore } from '@/shared/stores/auth'

describe('退出 AI 搜索', () => {
  it.each([false, true])('仅在原身份下恢复进入前的查询，身份变化为 %s', changed => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const scope = effectScope()
    const query = ref('原始查询')
    const ids = ref<string[] | null>(null)
    try {
      scope.run(() =>
        useSearchReturn(ids, () => {
          const saved = query.value
          query.value = ''
          return () => {
            query.value = saved
          }
        })
      )
      ids.value = ['a']
      expect(query.value).toBe('')
      query.value = '结果内查询'
      ids.value = []
      if (changed) {
        useAuthStore().setApiKey(null)
        query.value = ''
      }
      ids.value = null
      expect(query.value).toBe(changed ? '' : '原始查询')
    } finally {
      scope.stop()
      disposePinia(pinia)
    }
  })
})
