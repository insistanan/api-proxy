<template>
  <section class="space-y-5" aria-label="备忘录">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h2 class="text-lg font-semibold">
          备忘录 <span class="text-sm font-normal text-muted-foreground">{{ store.entries.length }} 张卡片</span>
        </h2>
        <p class="mt-1 text-sm text-muted-foreground">随手记录，按状态整理待办。</p>
      </div>
      <div class="flex flex-wrap gap-2">
        <UiButton
          prepend-icon="mdi-text"
          variant="outlined"
          :disabled="loading || busy || reloadRequired"
          @click="edit(null, 'text')"
          >写点什么</UiButton
        >
        <UiButton
          prepend-icon="mdi-plus"
          color="primary"
          :disabled="loading || busy || reloadRequired"
          @click="edit(null, 'todo')"
          >新建待办</UiButton
        >
      </div>
    </div>
    <div class="flex flex-wrap items-end gap-3">
      <AISearchPanel
        :key="searchSession"
        v-model:selected-ids="aiSelectedIds"
        class="min-w-0 flex-1"
        scope="备忘录"
        :items="aiItems"
        :searcher="aiApi.search"
      />
      <TooltipButton
        text="刷新备忘录"
        icon="mdi-refresh"
        aria-label="刷新备忘录"
        :disabled="loading || busy"
        @click="load"
      />
    </div>
    <div class="grid gap-5 lg:grid-cols-[180px_minmax(0,1fr)]">
      <nav aria-label="卡片分区" class="flex flex-wrap content-start gap-1.5 lg:flex-col">
        <button
          v-for="item in mainSections"
          :key="item.value"
          type="button"
          class="flex min-h-10 items-center gap-2 rounded-control px-3 py-2 text-sm transition-colors focus-visible:ring-2 focus-visible:ring-ring"
          :class="
            section === item.value
              ? 'bg-primary/12 font-medium text-primary'
              : 'text-muted-foreground hover:bg-muted hover:text-foreground'
          "
          :aria-pressed="section === item.value"
          @click="section = item.value"
        >
          <Icon :icon="item.icon" :size="17" /><span>{{ item.title }}</span
          ><span class="ml-auto pl-3 text-xs tabular-nums">{{ count(item.value) }}</span>
        </button>
        <p class="w-full px-3 pb-1 pt-2 text-xs font-medium text-muted-foreground">待办状态</p>
        <button
          v-for="item in memoStatuses"
          :key="item.value"
          type="button"
          class="flex min-h-10 items-center gap-2 rounded-control px-3 py-2 text-sm transition-colors focus-visible:ring-2 focus-visible:ring-ring"
          :class="
            section === item.value
              ? item.tone + ' font-medium'
              : 'text-muted-foreground hover:bg-muted hover:text-foreground'
          "
          :aria-pressed="section === item.value"
          @click="section = item.value"
        >
          <span class="flex size-6 items-center justify-center rounded-control" :class="item.tone"
            ><Icon :icon="item.icon" :size="16" /></span
          ><span>{{ item.title }}</span
          ><span class="ml-auto pl-3 text-xs tabular-nums">{{ count(item.value) }}</span>
        </button>
      </nav>
      <div class="min-w-0 space-y-4">
        <div class="flex items-center justify-between text-xs text-muted-foreground">
          <span role="status">{{ filtered.length }} 张卡片</span><span>最近更新在前</span>
        </div>
        <UiAlert v-if="error" :type="reloadRequired ? 'error' : 'warning'"
          >{{ error }}
          <UiButton size="small" variant="text" :disabled="busy || loading" @click="load">重新加载</UiButton></UiAlert
        >
        <p v-if="loading" role="status" class="py-12 text-center text-sm text-muted-foreground">正在加载备忘录…</p>
        <template v-else-if="!reloadRequired">
          <div v-if="pageEntries.length" class="grid items-start gap-4 xl:grid-cols-2 2xl:grid-cols-3">
            <MemoCard
              v-for="entry in pageEntries"
              :key="entry.id + ':' + entry.revision"
              :entry="entry"
              :busy="busy"
              @edit="edit(entry, entry.kind)"
              @remove="askRemove(entry)"
              @status="changeStatus(entry, $event)"
            />
          </div>
          <EmptyState v-else-if="store.entries.length" icon="mdi-text" title="没有匹配的卡片">
            <UiButton variant="outlined" @click="resetFilters">查看全部卡片</UiButton>
          </EmptyState>
          <EmptyState v-else icon="mdi-text" title="这里还没有卡片">
            <div class="flex flex-wrap justify-center gap-2">
              <UiButton variant="outlined" :disabled="busy" @click="edit(null, 'text')">写文本</UiButton>
              <UiButton color="primary" :disabled="busy" @click="edit(null, 'todo')">新建待办</UiButton>
            </div>
          </EmptyState>
          <UiPagination v-if="pageCount > 1" v-model="page" :length="pageCount" aria-label="备忘录分页" />
        </template>
      </div>
    </div>
    <MemoEditDialog
      v-if="editOpen"
      v-model="editOpen"
      :entry="editing"
      :kind="editingKind"
      :categories="categories"
      @saved="store.upsert"
      @reload="load"
    />
    <DraftGuard :dirty="false" :busy="busy" guard-updates />
    <ConfirmDialog v-bind="confirmDialog" />
  </section>
</template>
<script setup lang="ts">
import { useSearchReturn } from '@/shared/composables/useSearchReturn'
import { computed, ref, watch } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useAuthStore } from '@/shared/stores/auth'
import { useMemo } from '@/features/memo/composables/useMemo'
import { memoStatuses } from '@/features/memo/status'
import MemoCard from '@/features/memo/components/MemoCard.vue'
import MemoEditDialog from '@/features/memo/components/MemoEditDialog.vue'
import type { MemoEntry, MemoKind } from '@/types/memo'
import AISearchPanel from '@/shared/components/ai/AISearchPanel.vue'
import { aiApi } from '@/api/ai'

const {
  store,
  search,
  section,
  loading,
  busy,
  error,
  reloadRequired,
  categories,
  filtered: matched,
  count,
  load,
  remove,
  changeStatus
} = useMemo()
const aiSelectedIds = ref<string[] | null>(null)
const filtered = computed(() => {
  if (aiSelectedIds.value === null) return matched.value
  const byId = new Map(matched.value.map(entry => [entry.id, entry]))
  return aiSelectedIds.value.flatMap(id => byId.get(id) ?? [])
})
const { askConfirm, cancelConfirm, dialog: confirmDialog } = useConfirm()
const mainSections = [
  { value: 'all', title: '全部卡片', icon: 'mdi-view-grid-outline' },
  { value: 'text', title: '文本卡片', icon: 'mdi-text' },
  { value: 'todo', title: '全部待办', icon: 'mdi-clipboard-check-outline' }
]
const page = ref(1)
const pageCount = computed(() => Math.max(1, Math.ceil(filtered.value.length / 24)))
const pageEntries = computed(() => filtered.value.slice((page.value - 1) * 24, page.value * 24))
watch(
  [search, section],
  () => {
    page.value = 1
  },
  { flush: 'sync' }
)
useSearchReturn(aiSelectedIds, () => {
  const previousPage = page.value
  page.value = 1
  return () => {
    page.value = previousPage
  }
})
watch(pageCount, count => {
  page.value = Math.min(page.value, count)
})
const editOpen = ref(false),
  editing = ref<MemoEntry | null>(null),
  editingKind = ref<MemoKind>('text')
const auth = useAuthStore()
const aiItems = computed(() =>
  store.entries.map(entry => ({
    id: entry.id,
    title: entry.title || '文本卡片',
    content: [entry.content, ...entry.attachments.map(item => item.name)].join('\n'),
    tags: [
      memoStatuses.find(item => item.value === entry.status)?.title,
      entry.kind === 'todo' ? '待办' : '文本'
    ].filter((value): value is string => !!value),
    category: entry.category
  }))
)
watch(
  () => auth.generation,
  () => {
    cancelConfirm()
    editOpen.value = false
    editing.value = null
  },
  { flush: 'sync' }
)
function edit(entry: MemoEntry | null, kind: MemoKind) {
  editing.value = entry
  editingKind.value = kind
  editOpen.value = true
}
const searchSession = ref(0)
function resetFilters() {
  searchSession.value++
  aiSelectedIds.value = null
  search.value = ''
  section.value = 'all'
  page.value = 1
}
function askRemove(entry: MemoEntry) {
  askConfirm({
    message:
      entry.kind === 'todo'
        ? entry.title
          ? `删除待办「${entry.title}」？`
          : '删除这条待办事项？'
        : '删除这张文本卡片？',
    confirmText: '删除卡片',
    action: () => remove(entry)
  })
}
</script>
