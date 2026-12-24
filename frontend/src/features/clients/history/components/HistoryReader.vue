<template>
  <div
    class="flex flex-col gap-3"
    :class="
      embedded ? 'h-[58dvh] min-h-[24rem]' : 'h-[calc(100dvh_-_var(--app-header-height,56px)_-_9rem)] min-h-[32rem]'
    "
  >
    <div class="panel-surface shrink-0 space-y-2.5 p-3">
      <div class="flex flex-wrap items-center gap-2">
        <UiButton
          v-if="!embedded"
          icon="mdi-arrow-left"
          variant="text"
          size="small"
          title="返回列表"
          aria-label="返回列表"
          :disabled="deleting"
          @click="emit('close')"
        />
        <div class="min-w-0 flex-1 basis-48">
          <h2 class="truncate font-semibold" :title="current.title">{{ current.title || current.id }}</h2>
          <div class="mt-1 flex items-center gap-2 text-xs text-muted-foreground">
            <span class="min-w-0 truncate" :title="current.project">{{ current.project || '未记录项目目录' }}</span>
            <button
              type="button"
              class="max-w-[45%] shrink-0 truncate rounded-badge bg-muted px-2 py-0.5 font-mono hover:text-primary"
              :title="current.id"
              aria-label="复制会话 ID"
              @click="copyText(current.id, '会话 ID 已复制')"
            >
              {{ current.id }}
            </button>
          </div>
        </div>
        <div class="ml-auto flex flex-wrap items-center gap-1">
          <UiBadge v-if="hasChanged" color="primary" role="status">{{
            newMessages ? `${newMessages} 条新消息` : '内容已更新'
          }}</UiBadge>
          <UiButton
            v-if="hasChanged"
            variant="tonal"
            color="primary"
            size="small"
            :disabled="loading"
            @click="loadPage(-1, 'end')"
            >查看最新</UiButton
          >
          <UiButton
            prepend-icon="mdi-content-copy"
            size="small"
            variant="text"
            :title="current.resume ? '请在对应项目和相同的客户端环境下运行恢复命令' : current.resumeReason"
            @click="copyText(current.resume || current.id, current.resume ? '恢复命令已复制' : '会话 ID 已复制')"
            >{{ current.resume ? '复制恢复命令' : '复制 ID' }}</UiButton
          >
          <UiButton
            icon="mdi-refresh"
            variant="text"
            size="small"
            title="刷新"
            aria-label="刷新"
            :loading="loading"
            @click="loadPage(page?.offset ?? -1, 'preserve')"
          />
          <UiButton
            v-if="!embedded"
            icon="mdi-delete"
            variant="text"
            size="small"
            color="error"
            aria-label="删除"
            title="删除"
            :disabled="deleting"
            @click="emit('remove', current)"
          />
          <UiButton
            icon="mdi-format-list-bulleted"
            size="small"
            variant="text"
            :active="isOutlineOpen"
            :aria-expanded="isOutlineOpen"
            :title="isOutlineOpen ? '收起目录' : '展开目录'"
            aria-label="切换对话目录"
            @click="isOutlineOpen = !isOutlineOpen"
          />
        </div>
      </div>
      <form class="flex flex-wrap items-center gap-2 border-t border-border pt-2.5" @submit.prevent="find">
        <UiToggleGroup v-model="mode" aria-label="阅读模式">
          <UiButton value="all" size="x-small">全部</UiButton>
          <UiButton value="dialogue" size="x-small">对话</UiButton>
          <UiButton value="changes" size="x-small">改动</UiButton>
        </UiToggleGroup>
        <UiInput
          v-model="search"
          placeholder="在此会话中查找…"
          aria-label="在此会话中查找"
          prepend-inner-icon="mdi-magnify"
          density="compact"
          clearable
          hide-details
          class="min-w-40 flex-1"
        />
        <UiButton
          type="submit"
          variant="tonal"
          color="primary"
          size="small"
          :loading="searching"
          :disabled="loading || !search?.trim()"
          >查找</UiButton
        >
        <div v-if="matches.length" class="flex items-center gap-1 text-xs tabular-nums">
          <span aria-live="polite"
            >{{ matchPosition + 1 }} / {{ matches.length }}{{ truncated ? '（前 200 项）' : '' }}</span
          >
          <UiButton
            icon="mdi-chevron-up"
            size="x-small"
            variant="text"
            title="上一处"
            aria-label="上一处"
            :disabled="loading || searching"
            @click="jumpMatch(-1)"
          />
          <UiButton
            icon="mdi-chevron-down"
            size="x-small"
            variant="text"
            title="下一处"
            aria-label="下一处"
            :disabled="loading || searching"
            @click="jumpMatch(1)"
          />
        </div>
        <span v-if="searchNotice" class="text-xs text-muted-foreground" role="status">{{ searchNotice }}</span>
        <div class="flex gap-1">
          <UiButton
            icon="mdi-unfold-more-horizontal"
            size="small"
            variant="text"
            title="展开全部折叠块"
            aria-label="展开全部折叠块"
            @click="expandBlocks(true)"
          />
          <UiButton
            icon="mdi-arrow-collapse-up"
            size="small"
            variant="text"
            title="收起全部折叠块"
            aria-label="收起全部折叠块"
            @click="expandBlocks(false)"
          />
        </div>
      </form>
    </div>
    <UiAlert v-if="deleteError || error" type="error">{{ deleteError || error }}</UiAlert>
    <UiAlert v-for="(notice, index) in page?.notices" :key="index" type="warning">{{ notice }}</UiAlert>
    <div v-if="!page && loading" role="status" class="panel-surface p-8 text-center text-muted-foreground">
      正在读取会话…
    </div>
    <div
      v-if="page"
      class="relative grid min-h-0 flex-1 grid-cols-1 grid-rows-1 gap-3"
      :class="{ 'lg:grid-cols-[minmax(0,1fr)_17rem]': isOutlineOpen }"
    >
      <div class="flex min-h-0 min-w-0 flex-col gap-2" :class="{ 'max-lg:invisible': isOutlineOpen }">
        <div
          ref="reader"
          data-history-reader
          aria-label="会话消息"
          role="region"
          tabindex="0"
          class="min-h-0 flex-1 overflow-y-auto overscroll-contain rounded-card pr-1 [overflow-anchor:none]"
          @scroll.passive="onScroll()"
        >
          <div ref="content" class="space-y-3">
            <HistoryMessageCard
              v-for="row in rows"
              :key="page.revision + ':' + row.index"
              :session-key="session.key"
              :revision="page.revision"
              :index="row.index"
              :message="row.message"
              :blocks="row.blocks"
              :hit="activeMatch?.index === row.index ? activeMatch : undefined"
              :expansion="expansion"
            />
            <div
              v-if="!rows.length"
              class="panel-surface flex flex-col items-center gap-3 p-8 text-sm text-muted-foreground"
              role="status"
            >
              <Icon icon="mdi-text-box-search-outline" size="x-large" />
              <span>{{ mode === 'all' ? '暂无消息' : '本页没有符合当前模式的内容' }}</span>
              <UiButton v-if="mode !== 'all'" color="primary" size="small" variant="tonal" @click="mode = 'all'"
                >切换为全部</UiButton
              >
            </div>
          </div>
        </div>
        <nav class="panel-surface flex flex-wrap items-center justify-center gap-1 p-1.5" aria-label="消息分页">
          <UiButton size="x-small" variant="text" :disabled="loading || !page.offset" @click="loadPage(0)"
            >回到开头</UiButton
          >
          <UiButton
            size="x-small"
            variant="text"
            :disabled="loading || !page.offset"
            @click="loadPage(Math.max(0, page.offset - HISTORY_MESSAGE_PAGE_SIZE))"
            >上一页</UiButton
          >
          <span class="px-2 text-xs tabular-nums text-muted-foreground"
            >第 {{ page.total ? page.offset + 1 : 0 }}–{{ end }} / 共 {{ page.total }} 条</span
          >
          <UiButton size="x-small" variant="text" :disabled="loading || end >= page.total" @click="loadPage(end)"
            >下一页</UiButton
          >
          <UiButton size="x-small" variant="text" :disabled="loading" @click="loadPage(-1, 'end')">最新</UiButton>
        </nav>
      </div>
      <HistoryTurnOutline
        v-show="isOutlineOpen"
        class="max-lg:absolute max-lg:inset-0"
        :turns="page.turns"
        :active-turn-index="activeTurnIndex"
        :open="isOutlineOpen"
        @jump="jump"
        @close="isOutlineOpen = false"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, shallowRef, watch } from 'vue'
import { HISTORY_MESSAGE_PAGE_SIZE, localHistory } from '@/api/local-sessions'
import type { HistoryMatch, LocalSession } from '@/types/agent-history'
import HistoryMessageCard from '@/features/clients/history/components/HistoryMessageCard.vue'
import HistoryTurnOutline from '@/features/clients/history/components/HistoryTurnOutline.vue'
import { jumpMode, revealHit, visibleBlocks, type ReaderMode } from '@/features/clients/history/historyReader'
import { useHistoryPages } from '@/features/clients/history/useHistoryPages'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { apiErrorText } from '@/shared/services/http'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import Icon from '@/shared/ui/icon/Icon.vue'

const props = defineProps<{ session: LocalSession; deleting?: boolean; deleteError?: string; embedded?: boolean }>()
const emit = defineEmits<{ close: []; remove: [session: LocalSession] }>()
const { copyText } = useClipboard()
const reader = ref<HTMLElement>()
const content = ref<HTMLElement>()
const { page, end, error, loading, activeTurnIndex, newMessages, hasChanged, loadPage, onScroll, revealMessage } =
  useHistoryPages(props.session.key, reader)
const current = computed(() => page.value?.session ?? props.session)
const mode = ref<ReaderMode>('all')
const rows = computed(() => {
  const value = page.value
  if (!value) return []
  return value.messages
    .map((message, index) => ({
      index: value.offset + index,
      message,
      blocks: visibleBlocks(message, mode.value)
    }))
    .filter(row => row.blocks.length)
})
const wideScreen = window.matchMedia?.('(min-width: 64rem)')
const isOutlineOpen = ref(wideScreen?.matches ?? window.innerWidth >= 1024)
function resizeOutline(event: MediaQueryListEvent) {
  isOutlineOpen.value = event.matches
}
wideScreen?.addEventListener('change', resizeOutline)
onUnmounted(() => wideScreen?.removeEventListener('change', resizeOutline))
watch(
  content,
  (element, _, onCleanup) => {
    if (!element || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => onScroll())
    observer.observe(element)
    if (reader.value) observer.observe(reader.value)
    onCleanup(() => observer.disconnect())
  },
  { flush: 'post' }
)
watch(mode, () => onScroll(true), { flush: 'post' })

const expansion = ref({ version: 0, expanded: false })
function expandBlocks(expanded: boolean) {
  expansion.value = { version: expansion.value.version + 1, expanded }
}

const search = ref<string | null>('')
const searching = ref(false)
const searches = useLatestLoad(searching)
const searchNotice = ref('')
const matches = shallowRef<HistoryMatch[]>([])
const matchPosition = ref(-1)
const activeMatch = computed(() => matches.value[matchPosition.value])
const truncated = ref(false)

function clearMatches() {
  matches.value = []
  matchPosition.value = -1
  searchNotice.value = ''
  truncated.value = false
}
watch(search, () => {
  searches.invalidate()
  clearMatches()
})
watch(() => page.value?.revision, clearMatches)

async function jump(index: number, match?: HistoryMatch) {
  if (!page.value) return
  if (!(wideScreen?.matches ?? window.innerWidth >= 1024)) isOutlineOpen.value = false
  if (!match) activeTurnIndex.value = index
  const revision = page.value.revision
  if (index < page.value.offset || index >= end.value) {
    const offset = Math.floor(index / HISTORY_MESSAGE_PAGE_SIZE) * HISTORY_MESSAGE_PAGE_SIZE
    if (!(await loadPage(offset))) {
      onScroll(true)
      return
    }
  }
  if (page.value?.revision !== revision) {
    searchNotice.value = '会话已更新，请重新定位'
    return
  }
  if (match && match !== activeMatch.value) return
  const target = page.value.messages[index - page.value.offset]
  if (!target) return
  mode.value = jumpMode(mode.value, target, match?.block)
  await nextTick()
  const hit = match && reader.value?.querySelector<HTMLElement>('[data-history-hit]')
  if (hit) revealHit(hit)
  else revealMessage(index)
}

async function jumpMatch(direction: number) {
  const count = matches.value.length
  if (!count) return
  matchPosition.value = (matchPosition.value + direction + count) % count
  const match = activeMatch.value
  if (match) await jump(match.index, match)
}

function find() {
  const query = search.value?.trim()
  if (!query || !page.value) return
  clearMatches()
  error.value = ''
  return searches.run(
    signal => localHistory.search(props.session.key, query, signal),
    async (result, signal) => {
      if (page.value?.revision !== result.revision) {
        if (!(await loadPage(page.value?.offset ?? 0, 'preserve')) || signal.aborted) return
        if (page.value?.revision !== result.revision) throw new Error('会话在搜索期间发生变化，请重新查找')
      }
      matches.value = result.matches
      truncated.value = result.truncated
      if (result.matches.length) await jumpMatch(1)
      else searchNotice.value = '此会话中未找到匹配内容'
    },
    cause => {
      error.value = apiErrorText(cause)
    }
  )
}
</script>
