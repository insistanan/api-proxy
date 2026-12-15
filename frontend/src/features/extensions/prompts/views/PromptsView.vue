<template>
  <div class="min-w-0 space-y-4">
    <UiTabs v-model="tab" class="w-fit" aria-label="提示词">
      <UiButton role="tab" value="library" variant="text" prepend-icon="mdi-text">提示词库</UiButton>
      <UiButton role="tab" value="chains" variant="text" prepend-icon="mdi-source-branch">提示词链</UiButton>
    </UiTabs>
    <PromptChains v-if="chainsOpened" v-show="tab === 'chains'" :active="tab === 'chains'" />
    <section v-show="tab === 'library'" class="space-y-4" aria-label="常用提示词库">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-lg font-semibold">
            提示词库 <span class="text-sm font-normal text-muted-foreground">{{ store.entries.length }} 条</span>
          </h2>
          <p class="mt-1 text-sm text-muted-foreground">保存常用提示词，随时复制、分享或导入。</p>
        </div>
        <div class="flex flex-wrap gap-2">
          <UiButton :disabled="loading || !!error || busy" @click="importOpen = true">导入</UiButton>
          <UiButton :disabled="!store.entries.length || loading || !!error || busy" @click="share(store.entries)"
            >导出全部</UiButton
          >
          <TooltipButton
            text="新建提示词"
            icon="mdi-plus"
            aria-label="新建提示词"
            size="default"
            color="primary"
            variant="solid"
            :disabled="busy"
            @click="edit(null)"
          />
        </div>
      </div>
      <ResourceToolbar
        label="筛选提示词"
        :filtered="!!(search || tag || aiSelectedIds)"
        @reset="
          () => {
            searchSession++
            aiSelectedIds = null
            search = ''
            tag = ''
          }
        "
      >
        <template #search>
          <AISearchPanel
            :key="searchSession"
            v-model:selected-ids="aiSelectedIds"
            class="min-w-0 flex-1"
            scope="提示词"
            :items="aiItems"
            :searcher="aiApi.search"
          />
        </template>
        <template #filters>
          <UiSelect
            v-model="tag"
            class="min-w-0 flex-[1_1_10rem]"
            label="标签筛选"
            density="compact"
            :items="[{ title: '全部标签', value: '' }, ...tags.map(value => ({ title: value, value }))]"
          />
        </template>
        <template #batch>
          <div
            v-if="!loading && !error && (filtered.length || selected.length)"
            class="flex flex-wrap items-center gap-2 border-t border-border pt-2 text-sm text-muted-foreground"
          >
            <span role="status"
              >显示 {{ filtered.length }} 条，跨页已选 {{ selected.length }} 条<span v-if="busy">
                · 正在处理…</span
              ></span
            >
            <TooltipButton
              text="全选当前结果"
              icon="mdi-select-all"
              aria-label="全选当前结果"
              :disabled="busy || !filtered.length"
              @click="selectVisible"
            />
            <TooltipButton
              v-if="selection.length"
              text="清空选择"
              icon="mdi-close"
              aria-label="清空选择"
              :disabled="busy"
              @click="selection = []"
            />
            <template v-if="selected.length">
              <TooltipButton
                text="分享所选"
                icon="mdi-share-variant"
                :aria-label="`分享所选 ${selected.length} 条提示词`"
                :disabled="busy"
                @click="share(selected)"
              />
              <TooltipButton
                text="修改标签"
                icon="mdi-tag-multiple"
                :aria-label="`修改标签（${selected.length} 条）`"
                :disabled="busy"
                @click="openBatchTags"
              />
              <TooltipButton
                text="删除所选"
                icon="mdi-delete"
                color="error"
                :aria-label="`删除所选（${selected.length} 条）`"
                :disabled="busy"
                @click="askRemoveMany"
              />
            </template>
          </div>
        </template>
      </ResourceToolbar>
      <UiAlert v-if="error" type="error"
        >{{ error }}
        <TooltipButton
          text="重新加载"
          icon="mdi-refresh"
          aria-label="重新加载"
          :disabled="loading || busy"
          @click="load"
      /></UiAlert>
      <UiAlert v-if="batchError && !batchTagsOpen" type="error">
        <p class="whitespace-pre-wrap break-words">{{ batchError }}</p>
        <TooltipButton
          text="重新加载提示词"
          icon="mdi-refresh"
          aria-label="重新加载提示词"
          :disabled="loading || busy"
          @click="load"
        />
      </UiAlert>
      <p v-if="loading" role="status" class="py-8 text-center text-sm text-muted-foreground">正在加载提示词…</p>
      <template v-else-if="!error">
        <div v-if="filtered.length" class="grid items-start gap-4 lg:grid-cols-2 2xl:grid-cols-3">
          <div v-for="(lane, laneIndex) in cardLanes" :key="laneIndex" class="flex min-w-0 flex-col gap-4">
            <PromptCard
              v-for="entry in lane"
              :key="entry.id"
              :entry="entry"
              :selected="selection.includes(entry.id)"
              :busy="busy"
              @select="select(entry.id, $event)"
              @share="share([entry])"
              @edit="edit(entry)"
              @pin="togglePin(entry)"
              @remove="askRemove(entry)"
            />
          </div>
        </div>
        <EmptyState
          v-else
          variant="panel"
          icon="mdi-text"
          :title="store.entries.length ? '没有匹配的提示词' : '保存你的第一条提示词'"
          :description="
            store.entries.length ? '试试其他关键词或标签。' : '点击“新建提示词”，也可以导入别人分享的提示词。'
          "
        />
        <UiPagination v-if="pageCount > 1" v-model="page" :length="pageCount" aria-label="提示词分页" />
      </template>
      <PromptEditDialog v-if="editOpen" v-model="editOpen" :entry="editing" @saved="store.upsert" />
      <PromptShareDialog v-if="shareOpen" v-model="shareOpen" :prompts="sharing" />
      <PromptImportDialog v-if="importOpen" v-model="importOpen" />
      <PromptBatchTagsDialog
        v-if="batchTagsOpen"
        v-model="batchTagsOpen"
        :entries="selected"
        :busy="busy"
        :error="batchError"
        @save="applyBatchTags"
      />
      <DraftGuard :dirty="false" :busy="busy" guard-updates />
      <ConfirmDialog v-bind="confirmDialog" />
    </section>
  </div>
</template>
<script setup lang="ts">
import { useRoute, useRouter } from 'vue-router'
import { useSearchReturn } from '@/shared/composables/useSearchReturn'
import { computed, nextTick, defineAsyncComponent, onMounted, onScopeDispose, ref, watch } from 'vue'
import ResourceToolbar from '@/shared/components/layout/ResourceToolbar.vue'
import UiTabs from '@/shared/ui/navigation/Tabs.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import { MAX_PROMPTS } from '@/features/extensions/prompts/utils/promptShare'
import { useAuthStore } from '@/shared/stores/auth'
import { usePromptLibrary } from '@/features/extensions/prompts/composables/usePromptLibrary'
import PromptCard from '@/features/extensions/prompts/components/PromptCard.vue'
import PromptEditDialog from '@/features/extensions/prompts/components/PromptEditDialog.vue'
import PromptShareDialog from '@/features/extensions/prompts/components/PromptShareDialog.vue'
import PromptImportDialog from '@/features/extensions/prompts/components/PromptImportDialog.vue'
import PromptBatchTagsDialog from '@/features/extensions/prompts/components/PromptBatchTagsDialog.vue'
import type { PromptSnippet, SharedPrompt } from '@/types/prompt-library'
import AISearchPanel from '@/shared/components/ai/AISearchPanel.vue'
import { aiApi } from '@/api/ai'

const PromptChains = defineAsyncComponent(() => import('@/features/extensions/prompts/components/PromptChains.vue'))
const route = useRoute(),
  router = useRouter()
const tab = computed<string>({
  get: () => (route.query.tab === 'chains' ? 'chains' : 'library'),
  set: (value: string) => {
    void router.replace({ query: { ...route.query, tab: value === 'chains' ? value : undefined } })
  }
})
const chainsOpened = ref(tab.value === 'chains')
watch(tab, value => {
  if (value === 'chains') chainsOpened.value = true
})

const {
  store,
  search,
  tag,
  loading,
  error,
  batchError,
  busy,
  selection,
  tags,
  filtered: matched,
  selected,
  load,
  togglePin,
  remove,
  removeMany,
  updateTags
} = usePromptLibrary()
const searchSession = ref(0)
const aiSelectedIds = ref<string[] | null>(null)
const filtered = computed(() => {
  if (aiSelectedIds.value === null) return matched.value
  const byId = new Map(matched.value.map(entry => [entry.id, entry]))
  return aiSelectedIds.value.flatMap(id => byId.get(id) ?? [])
})
function selectVisible() {
  selection.value = [...new Set([...selection.value, ...filtered.value.map(entry => entry.id)])]
}
const { askConfirm, cancelConfirm, dialog: confirmDialog } = useConfirm()
const { showToast } = useToast()
const page = ref(1)
const pageCount = computed(() => Math.max(1, Math.ceil(filtered.value.length / 24)))
const pageEntries = computed(() => filtered.value.slice((page.value - 1) * 24, page.value * 24))
const columnCount = ref(typeof window === 'undefined' ? 1 : getColumnCount())
function getColumnCount() {
  return window.innerWidth >= 1536 ? 3 : window.innerWidth >= 1024 ? 2 : 1
}
function updateColumns() {
  columnCount.value = getColumnCount()
}
onMounted(() => window.addEventListener('resize', updateColumns))
onScopeDispose(() => window.removeEventListener('resize', updateColumns))
const cardLanes = computed(() =>
  Array.from({ length: columnCount.value }, (_, column) =>
    pageEntries.value.filter((_, index) => index % columnCount.value === column)
  )
)
watch(
  [search, tag],
  () => {
    page.value = 1
  },
  { flush: 'sync' }
)
useSearchReturn(aiSelectedIds, () => {
  const previousPage = page.value
  const previousTop = window.scrollY
  page.value = 1
  return () => {
    page.value = previousPage
    void nextTick(() => window.scrollTo({ top: previousTop, behavior: 'instant' }))
  }
})
watch(pageCount, count => {
  page.value = Math.min(page.value, count)
})
const editOpen = ref(false),
  shareOpen = ref(false),
  importOpen = ref(false),
  batchTagsOpen = ref(false)
const editing = ref<PromptSnippet | null>(null),
  sharing = ref<SharedPrompt[]>([])
const auth = useAuthStore()
const aiItems = computed(() =>
  store.entries.map(entry => ({
    id: entry.id,
    title: entry.title,
    content: entry.content,
    tags: entry.tags,
    category: '提示词'
  }))
)
watch(
  () => auth.generation,
  () => {
    cancelConfirm()
    editOpen.value = false
    shareOpen.value = false
    importOpen.value = false
    batchTagsOpen.value = false
    editing.value = null
    sharing.value = []
    selection.value = []
  },
  { flush: 'sync' }
)
function edit(entry: PromptSnippet | null) {
  editing.value = entry
  editOpen.value = true
}
function share(entries: SharedPrompt[]) {
  if (entries.length > MAX_PROMPTS) {
    showToast(`每个分享包最多 ${MAX_PROMPTS} 条，请分批选择后分享`, 'info')
    return
  }
  sharing.value = entries.map(entry => ({ title: entry.title, content: entry.content, tags: [...entry.tags] }))
  shareOpen.value = true
}
function select(id: string, checked: boolean) {
  selection.value = checked ? [...new Set([...selection.value, id])] : selection.value.filter(value => value !== id)
}
function askRemove(entry: PromptSnippet) {
  askConfirm({
    message: `删除提示词「${entry.title}」？此操作不可恢复。`,
    confirmText: '删除',
    action: () => remove(entry)
  })
}
function openBatchTags() {
  batchError.value = ''
  batchTagsOpen.value = true
}
async function applyBatchTags(tags: string[]) {
  const result = await updateTags(selected.value, tags)
  if (result) batchTagsOpen.value = false
}
function askRemoveMany() {
  const entries = [...selected.value]
  if (!entries.length) return
  askConfirm({
    message: `确定删除选中的 ${entries.length} 条提示词？此操作不可恢复。`,
    confirmText: '删除所选',
    action: () => removeMany(entries)
  })
}
</script>
