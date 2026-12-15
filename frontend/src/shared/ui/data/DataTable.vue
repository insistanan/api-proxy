<template>
  <div class="panel-surface relative min-w-0 overflow-hidden" :aria-busy="loading || undefined">
    <p
      v-if="loading && rows.length"
      role="status"
      class="pointer-events-none absolute right-2 top-1 rounded-control bg-popover px-2 py-1 text-xs"
    >
      正在刷新，当前显示上次结果
    </p>
    <div v-if="showSelect && modelValue?.length" class="flex items-center gap-2 px-3 py-2 text-sm">
      <span role="status">本页已选 {{ pageSelected }} 条 · 总计已选 {{ modelValue.length }} 条</span>
      <button type="button" class="text-primary" @click="emit('update:modelValue', [])">清空全部选择</button>
    </div>
    <div class="ui-table-scroll overflow-x-auto overscroll-x-contain">
      <table class="w-full border-collapse text-sm">
        <thead class="bg-muted/45 text-left text-xs text-muted-foreground">
          <tr>
            <th v-if="showSelect" class="p-3">
              <input
                type="checkbox"
                aria-label="选择本页全部"
                :checked="allSelected"
                :indeterminate="pageSelected > 0 && !allSelected"
                class="accent-primary"
                @change="selectPage(($event.target as HTMLInputElement).checked)"
              />
            </th>
            <th
              v-for="header in headers"
              :key="header.key"
              :style="{ textAlign: alignment(header) }"
              class="px-3 py-3 font-medium whitespace-nowrap"
              :aria-sort="sortKey === header.key ? (descending ? 'descending' : 'ascending') : undefined"
            >
              <button
                v-if="header.sortable !== false && !server"
                type="button"
                class="inline-flex items-center gap-1.5 rounded-badge text-inherit transition-colors hover:text-foreground"
                @click="sort(header.key)"
              >
                {{ header.title }}<span v-if="sortKey === header.key">{{ descending ? '↓' : '↑' }}</span></button
              ><span v-else>{{ header.title }}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="(item, index) in rows"
            :key="String(keyFor(item) ?? index)"
            class="border-t border-border/70 transition-colors hover:bg-muted/30"
            :class="[showSelect && isSelected(item) ? 'bg-primary/5' : '', rowClickable ? 'cursor-pointer' : '']"
            :tabindex="rowClickable ? 0 : undefined"
            @keydown.enter.self="rowClickable && emit('rowClick', item)"
            @click="onRowClick(item, $event)"
          >
            <td v-if="showSelect" class="p-3">
              <input
                type="checkbox"
                :aria-label="`选择第 ${(currentPage - 1) * size + index + 1} 行`"
                :checked="isSelected(item)"
                class="accent-primary"
                @change="selectOne(item, ($event.target as HTMLInputElement).checked)"
              />
            </td>
            <td
              v-for="header in headers"
              :key="header.key"
              :style="{ textAlign: alignment(header) }"
              class="px-3 [overflow-wrap:anywhere] align-top leading-6 tabular-nums"
              :class="density === 'compact' ? 'py-2' : 'py-3'"
            >
              <slot :name="`item.${header.key}`" :item="item">{{ field(item, header.key) }}</slot>
            </td>
          </tr>
          <tr v-if="!rows.length">
            <td :colspan="headers.length + (showSelect ? 1 : 0)" class="p-8 text-center text-muted-foreground">
              {{ loading ? '正在加载…' : search ? '没有匹配的记录' : '暂无数据' }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <footer
      class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-t border-border bg-muted/15 px-3 py-2.5 text-xs text-muted-foreground"
    >
      <span class="tabular-nums">共 {{ total }} 条 · 第 {{ currentPage }} / {{ pageCount }} 页</span>
      <div class="flex flex-wrap items-center gap-3">
        <label class="flex items-center gap-2"
          >每页<select
            :value="size"
            class="field-surface min-h-8 border-border px-2 py-1 text-foreground outline-none"
            @change="changeSize(Number(($event.target as HTMLSelectElement).value))"
          >
            <option v-for="option in pageOptions" :key="option.value" :value="option.value">{{ option.title }}</option>
          </select></label
        ><Pagination
          :model-value="currentPage"
          :length="pageCount"
          :disabled="loading"
          @update:model-value="changePage"
        />
      </div>
    </footer>
  </div>
</template>
<script setup lang="ts" generic="T extends object, K = unknown">
import { computed, ref, watch } from 'vue'
import Pagination from '@/shared/ui/data/Pagination.vue'
interface Header {
  title: string
  key: string
  sortable?: boolean
  align?: string
  width?: string | number
}
const props = withDefaults(
  defineProps<{
    modelValue?: K[]
    headers: readonly Header[]
    items: T[]
    search?: string
    itemValue?: string
    itemKey?: string
    showSelect?: boolean
    itemsPerPage?: number
    itemsPerPageOptions?: readonly (number | { value: number; title: string })[]
    itemsLength?: number
    page?: number
    server?: boolean
    loading?: boolean
    density?: string
    rowClickable?: boolean
  }>(),
  { itemsPerPageOptions: () => [10, 25, 50] }
)
const emit = defineEmits<{
  'update:modelValue': [value: K[]]
  'update:page': [value: number]
  'update:itemsPerPage': [value: number]
  rowClick: [item: T]
}>()
function onRowClick(item: T, event: MouseEvent) {
  if (!props.rowClickable) return
  const target = event.target as HTMLElement | null
  if (target?.closest('button, a, input, select, textarea, label, [role="button"]')) return
  emit('rowClick', item)
}
defineSlots<{ [name: string]: (props: { item: T }) => unknown }>()
const localPage = ref(1)
const localSize = ref(props.itemsPerPage ?? 10)
const currentPage = computed(() => props.page ?? localPage.value)
const size = computed(() => (props.server ? (props.itemsPerPage ?? localSize.value) : localSize.value))
const sortKey = ref('')
const descending = ref(false)
const field = (item: T, key: string): unknown =>
  key
    .split('.')
    .reduce<unknown>(
      (value, key) => (value && typeof value === 'object' ? (value as Record<string, unknown>)[key] : undefined),
      item
    )
const keyFor = (item: T) => field(item, props.itemValue ?? props.itemKey ?? 'id') as K
const filtered = computed(() => {
  if (props.server) return props.items
  let result = props.search
    ? props.items.filter(item => JSON.stringify(item).toLocaleLowerCase().includes(props.search!.toLocaleLowerCase()))
    : [...props.items]
  if (sortKey.value)
    result = result.sort((a, b) => {
      const av = field(a, sortKey.value),
        bv = field(b, sortKey.value)
      const order =
        typeof av === 'number' && typeof bv === 'number'
          ? av - bv
          : String(av ?? '').localeCompare(String(bv ?? ''), 'zh-CN', { numeric: true })
      return descending.value ? -order : order
    })
  return result
})
const total = computed(() => (props.server ? (props.itemsLength ?? props.items.length) : filtered.value.length))
const pageCount = computed(() => (size.value === -1 ? 1 : Math.max(1, Math.ceil(total.value / size.value))))
const rows = computed(() =>
  props.server || size.value === -1
    ? filtered.value
    : filtered.value.slice((currentPage.value - 1) * size.value, currentPage.value * size.value)
)
const pageOptions = computed(() =>
  props.itemsPerPageOptions.map(option =>
    typeof option === 'number' ? { value: option, title: option === -1 ? '全部' : String(option) } : option
  )
)
const isSelected = (item: T) => props.modelValue?.includes(keyFor(item)) ?? false
function alignment(header: Header) {
  if (header.align === 'center') return 'center'
  if (header.align === 'end' || header.align === 'right' || header.key === 'actions') return 'right'
  if (!header.align && rows.value.length && typeof field(rows.value[0], header.key) === 'number') return 'right'
  return 'left'
}
const pageSelected = computed(() => rows.value.filter(isSelected).length)
const allSelected = computed(() => rows.value.length > 0 && rows.value.every(isSelected))
function selectOne(item: T, on: boolean) {
  const selected = new Set(props.modelValue ?? [])
  if (on) selected.add(keyFor(item))
  else selected.delete(keyFor(item))
  emit('update:modelValue', [...selected])
}
function selectPage(on: boolean) {
  const selected = new Set(props.modelValue ?? [])
  for (const item of rows.value) {
    if (on) selected.add(keyFor(item))
    else selected.delete(keyFor(item))
  }
  emit('update:modelValue', [...selected])
}
function changePage(page: number) {
  localPage.value = page
  emit('update:page', page)
}
function changeSize(value: number) {
  localSize.value = value
  emit('update:itemsPerPage', value)
  changePage(1)
}
function sort(key: string) {
  descending.value = sortKey.value === key ? !descending.value : false
  sortKey.value = key
}
watch(
  () => props.search,
  () => {
    if (!props.server) changePage(1)
  }
)
watch(
  () => [total.value, size.value],
  () => {
    if (!props.server && currentPage.value > pageCount.value) changePage(1)
  }
)
</script>
