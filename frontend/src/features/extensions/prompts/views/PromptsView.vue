<template>
  <section class="space-y-4" aria-label="常用提示词库">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div><h2 class="text-lg font-semibold">提示词库 <span class="text-sm font-normal text-muted-foreground">{{ store.entries.length }} 条</span></h2><p class="mt-1 text-sm text-muted-foreground">保存常用提示词，随时复制、分享或导入。</p></div>
      <div class="flex flex-wrap gap-2">
        <UiButton :disabled="loading || !!error || busy" @click="importOpen = true">导入</UiButton>
        <UiButton :disabled="!store.entries.length || loading || !!error" @click="share(store.entries)">导出全部</UiButton>
        <UiButton color="primary" prepend-icon="mdi-plus" :disabled="busy" @click="edit(null)">新建提示词</UiButton>
      </div>
    </div>
    <div class="grid gap-3 sm:grid-cols-2">
      <UiInput v-model="search" label="搜索提示词" placeholder="搜索标题、正文或标签" />
      <UiSelect v-model="tag" label="标签筛选" :items="[{ title: '全部标签', value: '' }, ...tags.map(value => ({ title: value, value }))]" />
    </div>
    <UiAlert v-if="error" type="error">{{ error }} <UiButton variant="text" :disabled="loading" @click="load">重新加载</UiButton></UiAlert>
    <p v-if="loading" role="status" class="py-8 text-center text-sm text-muted-foreground">正在加载提示词…</p>
    <template v-else-if="!error">
      <div v-if="filtered.length" class="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
        <span>显示 {{ filtered.length }} 条，已选 {{ selected.length }} 条</span>
        <UiButton size="small" variant="text" @click="selectVisible">全选当前结果</UiButton>
        <UiButton v-if="selection.length" size="small" variant="text" @click="selection = []">清空选择</UiButton>
        <UiButton v-if="selected.length" size="small" @click="share(selected)">分享所选</UiButton>
      </div>
      <div v-if="filtered.length" class="grid items-stretch gap-4 lg:grid-cols-2 2xl:grid-cols-3">
        <PromptCard v-for="entry in pageEntries" :key="entry.id" :entry="entry" :selected="selection.includes(entry.id)" :busy="busy" @select="select(entry.id, $event)" @share="share([entry])" @edit="edit(entry)" @pin="togglePin(entry)" @remove="askRemove(entry)" />
      </div>
      <EmptyState v-else variant="panel" icon="mdi-text" :title="store.entries.length ? '没有匹配的提示词' : '保存你的第一条提示词'" :description="store.entries.length ? '试试其他关键词或标签。' : '点击“新建提示词”，也可以导入别人分享的提示词。'" />
      <UiPagination v-if="pageCount > 1" v-model="page" :length="pageCount" aria-label="提示词分页" />
    </template>
    <PromptEditDialog v-if="editOpen" v-model="editOpen" :entry="editing" @saved="store.upsert" />
    <PromptShareDialog v-if="shareOpen" v-model="shareOpen" :prompts="sharing" />
    <PromptImportDialog v-if="importOpen" v-model="importOpen" />
    <DraftGuard :dirty="false" :busy="busy" guard-updates />
    <ConfirmDialog :model-value="pending !== null" :message="pending?.message ?? ''" :confirm-text="pending?.confirmText" @update:model-value="cancelConfirm" @confirm="acceptConfirm" />
  </section>
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import { MAX_PROMPTS } from '@/features/extensions/prompts/utils/promptShare'
import { useAuthStore } from '@/shared/stores/auth'
import { usePromptLibrary } from '@/features/extensions/prompts/composables/usePromptLibrary'
import PromptCard from '@/features/extensions/prompts/components/PromptCard.vue'
import PromptEditDialog from '@/features/extensions/prompts/components/PromptEditDialog.vue'
import PromptShareDialog from '@/features/extensions/prompts/components/PromptShareDialog.vue'
import PromptImportDialog from '@/features/extensions/prompts/components/PromptImportDialog.vue'
import type { PromptSnippet, SharedPrompt } from '@/types/prompt-library'

const { store, search, tag, loading, error, busy, selection, tags, filtered, selected, load, togglePin, remove, selectVisible } = usePromptLibrary()
const { pending, askConfirm, acceptConfirm, cancelConfirm } = useConfirm()
const { showToast } = useToast()
const page = ref(1)
const pageCount = computed(() => Math.max(1, Math.ceil(filtered.value.length / 24)))
const pageEntries = computed(() => filtered.value.slice((page.value - 1) * 24, page.value * 24))
watch([search, tag], () => { page.value = 1 })
watch(pageCount, count => { page.value = Math.min(page.value, count) })
const editOpen = ref(false), shareOpen = ref(false), importOpen = ref(false)
const editing = ref<PromptSnippet | null>(null), sharing = ref<SharedPrompt[]>([])
const auth = useAuthStore()
watch(() => auth.generation, () => { editOpen.value = false; shareOpen.value = false; importOpen.value = false; editing.value = null; sharing.value = []; selection.value = [] }, { flush: 'sync' })
function edit(entry: PromptSnippet | null) { editing.value = entry; editOpen.value = true }
function share(entries: SharedPrompt[]) {
  if (entries.length > MAX_PROMPTS) {
    showToast(`每个分享包最多 ${MAX_PROMPTS} 条，请分批选择后分享`, 'info')
    return
  }
  sharing.value = entries.map(entry => ({ title: entry.title, content: entry.content, tags: [...entry.tags] }))
  shareOpen.value = true
}
function select(id: string, checked: boolean) { selection.value = checked ? [...new Set([...selection.value, id])] : selection.value.filter(value => value !== id) }
function askRemove(entry: PromptSnippet) { askConfirm({ message: `删除提示词「${entry.title}」？此操作不可恢复。`, confirmText: '删除', action: () => remove(entry) }) }
</script>
