<template>
  <aside class="panel-surface flex min-h-0 min-w-0 flex-col gap-2 p-3" aria-label="对话目录">
    <div class="flex items-center gap-2">
      <h3 class="text-sm font-semibold">对话目录</h3>
      <UiBadge size="x-small">{{ turns.length }} 轮</UiBadge>
      <UiButton
        icon="mdi-chevron-right"
        size="x-small"
        variant="text"
        class="ml-auto"
        aria-label="收起目录"
        title="收起目录"
        @click="emit('close')"
      />
    </div>
    <UiInput
      v-model="query"
      placeholder="筛选目录…"
      aria-label="筛选目录"
      prepend-inner-icon="mdi-magnify"
      density="compact"
      clearable
      hide-details
    />
    <div ref="list" class="min-h-0 flex-1 space-y-1 overflow-y-auto overscroll-contain">
      <button
        v-for="turn in visibleTurns"
        :key="turn.index"
        type="button"
        class="flex w-full items-start gap-2 rounded-control border px-2 py-2 text-left text-sm transition-colors"
        :class="
          turn.index === activeTurnIndex
            ? 'border-primary/25 bg-primary/10 text-primary'
            : 'border-transparent hover:bg-muted'
        "
        :aria-current="turn.index === activeTurnIndex ? 'location' : undefined"
        :title="turn.title"
        @click="emit('jump', turn.index)"
      >
        <span class="min-w-5 shrink-0 rounded-badge bg-muted px-1 text-center text-xs leading-5 tabular-nums">{{
          turn.ordinal
        }}</span>
        <span class="min-w-0">
          <span class="line-clamp-2 leading-5 [overflow-wrap:anywhere]">{{ turn.title }}</span>
          <span v-if="turn.time" class="mt-1 block text-xs tabular-nums text-muted-foreground">{{
            formatClockTime(turn.time)
          }}</span>
        </span>
      </button>
      <p v-if="!filteredTurns.length" class="py-5 text-center text-xs text-muted-foreground">
        {{ query ? '没有匹配的目录项' : '暂无对话轮次' }}
      </p>
    </div>
    <UiPagination v-if="pages > 1" v-model="currentPage" :length="pages" aria-label="对话目录分页" />
  </aside>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import type { HistoryPage } from '@/types/agent-history'
import { turnPosition } from '@/features/clients/history/historyReader'
import UiButton from '@/shared/ui/button/Button.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import { formatClockTime } from '@/shared/utils/datetime'

const props = defineProps<{ turns: HistoryPage['turns']; activeTurnIndex: number; open: boolean }>()
const emit = defineEmits<{ close: []; jump: [index: number] }>()
const PAGE_SIZE = 100
const query = ref<string | null>('')
const currentPage = ref(1)
const list = ref<HTMLElement>()
const filteredTurns = computed(() => {
  const term = query.value?.trim().toLocaleLowerCase() ?? ''
  return props.turns
    .map((turn, index) => ({ ...turn, ordinal: index + 1 }))
    .filter(turn => turn.title.toLocaleLowerCase().includes(term))
})
const pages = computed(() => Math.max(1, Math.ceil(filteredTurns.value.length / PAGE_SIZE)))
const visibleTurns = computed(() =>
  filteredTurns.value.slice((currentPage.value - 1) * PAGE_SIZE, currentPage.value * PAGE_SIZE)
)

watch(query, () => {
  currentPage.value = 1
  if (list.value) list.value.scrollTop = 0
})
watch(currentPage, () => {
  if (list.value) list.value.scrollTop = 0
})
watch(pages, count => {
  currentPage.value = Math.min(count, currentPage.value)
})
watch(
  [() => props.activeTurnIndex, () => props.open, filteredTurns],
  async ([index, open, turns]) => {
    if (!open || index < 0) return
    const position = turnPosition(turns, index)
    if (turns[position]?.index !== index) return
    currentPage.value = Math.floor(position / PAGE_SIZE) + 1
    await nextTick()
    const item = list.value?.querySelector<HTMLElement>('[aria-current="location"]')
    if (!item || !list.value) return
    const viewport = list.value.getBoundingClientRect()
    const rect = item.getBoundingClientRect()
    if (rect.top < viewport.top) list.value.scrollTop += rect.top - viewport.top
    else if (rect.bottom > viewport.bottom) list.value.scrollTop += rect.bottom - viewport.bottom
  },
  { immediate: true }
)
</script>
