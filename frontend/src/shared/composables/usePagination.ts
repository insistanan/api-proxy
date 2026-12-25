import { computed, ref, watch, type Ref } from 'vue'

/**
 * 客户端列表分页：页码越界时自动收敛到最后一页，pageSize 变化时回到第一页。
 * 筛选条件变化后的重置由调用方调用 resetPage，以保留各自的同步/恢复时机。
 */
export function usePagination<T>(items: Ref<T[]>, pageSize: number | Ref<number>) {
  const page = ref(1)
  const size = computed(() => Math.max(1, typeof pageSize === 'number' ? pageSize : pageSize.value))
  const pageCount = computed(() => Math.max(1, Math.ceil(items.value.length / size.value)))
  const currentPage = computed(() => Math.max(1, Math.min(page.value, pageCount.value)))
  const pageItems = computed(() =>
    items.value.slice((currentPage.value - 1) * size.value, currentPage.value * size.value)
  )
  watch(pageCount, count => {
    page.value = Math.min(page.value, count)
  })
  if (typeof pageSize !== 'number') {
    watch(pageSize, () => {
      page.value = 1
    })
  }
  const resetPage = () => {
    page.value = 1
  }
  return { page, pageCount, currentPage, pageItems, resetPage }
}
