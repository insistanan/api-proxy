<template>
  <section class="space-y-4" aria-label="本机会话">
    <UiAlert v-if="deleting" type="info" role="status">正在备份并处理会话，请等待完成后再切换页面。</UiAlert>
    <HistorySessionList
      v-if="!selected"
      v-model:project="project"
      v-model:grouping="grouping"
      v-model:opened-groups="openedGroups"
      :sessions="sessions"
      :sources="sources"
      :projects="projects"
      :error="error"
      :loading="loading"
      :deleting="deleting"
      :total="total"
      :offset="listOffset"
      :page="listPage"
      :pages="listPages"
      @refresh="loadList(true)"
      @open="open"
      @remove="removeSession"
      @update:page="changePage"
    />
    <template v-else>
      <div class="flex flex-wrap items-center gap-3">
        <UiButton variant="text" @click="close(true)">返回列表</UiButton>
        <h2 class="min-w-0 flex-1 truncate text-lg font-semibold" :title="selected.title">{{ selected.title }}</h2>
        <UiButton v-if="selected.resume" variant="tonal" @click="copyText(selected.resume, '恢复命令已复制')"
          >复制恢复命令</UiButton
        >
        <UiButton variant="text" color="error" :disabled="deleting" @click="removeSession(selected)">安全删除</UiButton>
        <UiButton variant="text" :loading="loading" @click="loadPage(page?.offset ?? -1)">刷新</UiButton>
      </div>
      <p class="break-all text-xs text-muted-foreground">
        {{ selected.project || '未记录项目目录' }} · {{ selected.id }}
      </p>
      <p v-if="!selected.resume" class="text-xs text-muted-foreground">
        {{ selected.resumeReason || '此来源尚无已核实的通用恢复命令，请在原生客户端恢复。'
        }}<UiButton size="small" variant="text" @click="copyText(selected.id, '会话 ID 已复制')">复制会话 ID</UiButton>
      </p>
      <p v-else class="text-xs text-muted-foreground">请在对应项目和相同 Agent 数据目录环境下运行恢复命令。</p>
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <UiAlert v-for="(notice, index) in page?.notices" :key="index" type="warning">{{ notice }}</UiAlert>
      <div class="flex flex-wrap items-center gap-3">
        <UiToggleGroup v-model="mode"
          ><UiButton value="all">全部</UiButton><UiButton value="dialogue">对话</UiButton
          ><UiButton value="changes">改动</UiButton></UiToggleGroup
        >
        <UiInput
          v-model="search"
          label="在此会话中查找"
          density="compact"
          class="min-w-44 flex-1"
          @keyup.enter="find"
        />
        <UiButton variant="tonal" :loading="searching" @click="find">查找</UiButton>
        <UiButton variant="tonal" @click="latest"
          >最新<span v-if="newMessages"> · {{ newMessages }} 条新消息</span
          ><span v-else-if="changed"> · 内容已更新</span></UiButton
        >
      </div>
      <p v-if="changed && !following" class="text-xs text-muted-foreground">
        原生记录已更新，当前保留你的阅读位置；点击「最新」读取新版本。
      </p>
      <div v-if="matches.length" class="flex flex-wrap items-center gap-2 text-sm">
        <span>{{ matches.length }} 个命中{{ truncated ? '（仅展示前 200 项）' : '' }}</span>
        <UiButton size="small" variant="text" :disabled="loading || searching" @click="jumpMatch(-1)">上一处</UiButton
        ><UiButton size="small" variant="text" :disabled="loading || searching" @click="jumpMatch(1)">下一处</UiButton
        ><span>{{ matchPosition + 1 }} / {{ matches.length }}</span>
      </div>
      <p v-if="searchNotice" class="text-sm text-muted-foreground" role="status">{{ searchNotice }}</p>
      <div v-if="page" class="grid min-h-80 gap-4 lg:grid-cols-[minmax(0,1fr)_15rem]">
        <div
          ref="reader"
          class="history-reader max-h-[70vh] min-w-0 overflow-y-auto rounded-card border border-border p-4 [overflow-anchor:none]"
          @scroll.passive="onScroll"
        >
          <UiButton v-if="page.offset > 0" variant="text" :loading="loading" @click="previous">前 60 条消息</UiButton>
          <template v-for="(message, index) in page.messages" :key="`${page.revision}:${page.offset + index}`">
            <article
              v-if="message.blocks.some(visible)"
              :id="`history-message-${page.offset + index}`"
              class="border-b border-border py-5 last:border-0"
            >
              <div class="mb-3 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                <strong class="text-sm text-foreground">{{ roleName(message.role) }}</strong><span
                  >#{{ page.offset + index + 1 }}</span
                >
                <span v-if="message.time">{{ formatShortDateTime(message.time) }}</span><span v-if="message.model">{{
                  message.model
                }}</span>
                <span v-for="(value, name) in message.usage" :key="name"
                  >{{ usageName(String(name)) }} {{ value }}</span
                >
              </div>
              <div class="space-y-3">
                <template v-for="(block, blockIndex) in message.blocks" :key="blockIndex">
                  <HistoryContent
                    v-if="visible(block)"
                    :session-key="selected.key"
                    :revision="page.revision"
                    :message="page.offset + index"
                    :index="blockIndex"
                    :block="block"
                    :hit="
                      activeMatch && activeMatch.index === page.offset + index && activeMatch.block === blockIndex
                        ? activeMatch
                        : undefined
                    "
                  />
                </template>
              </div>
            </article>
          </template>
          <UiButton
            v-if="page.offset + page.messages.length < page.total"
            variant="text"
            :loading="loading"
            @click="next"
            >后 60 条消息</UiButton
          >
          <p class="mt-3 text-center text-xs text-muted-foreground">
            {{ page.total ? page.offset + 1 : 0 }}–{{ page.offset + page.messages.length }} / {{ page.total }} 条消息
          </p>
        </div>
        <aside class="max-h-[70vh] overflow-auto rounded-card border border-border p-3">
          <h3 class="mb-3 font-medium">对话目录 · {{ page.turns.length }}</h3>
          <UiInput v-model="turnQuery" label="筛选目录" density="compact" class="mb-3" />
          <button
            v-for="turn in visibleTurns"
            :key="turn.index"
            type="button"
            class="mb-2 block w-full rounded-control p-2 text-left text-sm hover:bg-muted"
            :class="turn.index >= page.offset && turn.index < page.offset + page.messages.length ? 'bg-muted' : ''"
            @click="jump(turn.index)"
          >
            {{ turn.ordinal }}. {{ turn.title }}
          </button>
          <p v-if="!filteredTurns.length" class="text-sm text-muted-foreground">没有匹配的目录项</p>
          <UiPagination
            v-if="turnPages > 1"
            v-model="turnPage"
            :length="turnPages"
            class="mt-3"
            aria-label="对话目录分页"
          />
        </aside>
      </div>
    </template>
    <UiAlert v-if="deleteResult" type="info"
      >{{ deleteResult.message }}<span class="mt-2 block break-all text-xs">备份位置：{{ deleteResult.backup }}</span
      ><UiButton v-if="deleteResult.undo" size="small" variant="text" :loading="deleting" @click="undoDelete"
        >撤销删除</UiButton
      ></UiAlert
    >
    <ConfirmDialog v-bind="confirmDialog" />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import type {
  HistoryBlock,
  HistoryPage,
  HistorySource,
  HistoryMatch,
  HistoryDeleteResult,
  LocalAgent,
  LocalSession
} from '@/types/agent-history'
import { HISTORY_LIST_PAGE_SIZE, localHistory } from '@/features/clients/history/service'
import HistoryContent from '@/features/clients/history/components/HistoryContent.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import HistorySessionList from '@/features/clients/history/components/HistorySessionList.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { formatShortDateTime } from '@/shared/utils/datetime'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useAuthStore } from '@/shared/stores/auth'

export interface LocalHistoryFilters {
  project: string
  grouping: string
  offset: number
  query?: string
}
const props = defineProps<{ agent: LocalAgent; globalQuery?: string; filters?: Map<string, LocalHistoryFilters> }>()
const emit = defineEmits<{ changed: [] }>()
const auth = useAuthStore(),
  { copyText } = useClipboard()
const { pending, askConfirm, dialog: confirmDialog, cancelConfirm } = useConfirm()
const deleting = ref(false),
  deleteResult = ref<HistoryDeleteResult>()
const sessions = ref<LocalSession[]>([]),
  sources = ref<HistorySource[]>([]),
  selected = ref<LocalSession>(),
  page = ref<HistoryPage>()
const search = ref(''),
  grouping = ref('project'),
  mode = ref('all'),
  error = ref(''),
  loading = ref(false)
const reader = ref<HTMLElement>(),
  following = ref(true),
  newMessages = ref(0)
const changed = ref(false),
  searching = ref(false),
  searchNotice = ref('')
const openedGroups = ref<Record<string, boolean>>({}),
  projects = ref<Record<string, number>>({}),
  project = ref(''),
  total = ref(0),
  listOffset = ref(0)
const listPage = computed(() => Math.floor(listOffset.value / HISTORY_LIST_PAGE_SIZE) + 1),
  listPages = computed(() => Math.max(1, Math.ceil(total.value / HISTORY_LIST_PAGE_SIZE)))
const turnQuery = ref(''),
  turnPage = ref(1)
const matches = ref<HistoryMatch[]>([]),
  matchPosition = ref(-1),
  truncated = ref(false)
const activeMatch = computed(() => matches.value[matchPosition.value])
const historyReads = useLatestLoad(loading),
  searches = useLatestLoad(searching),
  deletions = useLatestLoad(deleting)
const report = (cause: unknown) => {
  error.value = apiErrorText(cause)
}
let timer: ReturnType<typeof setTimeout> | undefined
let listScroll = 0
const filteredTurns = computed(() => {
  const value = turnQuery.value.trim().toLocaleLowerCase()
  return (page.value?.turns ?? [])
    .map((turn, index) => ({ ...turn, ordinal: index + 1 }))
    .filter(turn => turn.title.toLocaleLowerCase().includes(value))
})
const turnPages = computed(() => Math.max(1, Math.ceil(filteredTurns.value.length / 100)))
const visibleTurns = computed(() => filteredTurns.value.slice((turnPage.value - 1) * 100, turnPage.value * 100))
function roleName(role: string) {
  const names: Record<string, string> = { user: '你', assistant: 'Agent', tool: '工具', system: '系统' }
  return names[role] ?? role
}
function usageName(name: string) {
  const names: Record<string, string> = {
    input: '输入',
    output: '输出',
    cacheRead: '缓存读取',
    cacheWrite: '缓存写入',
    cost: '费用 $'
  }
  return names[name] ?? name
}
function deletionError(cause: unknown) {
  const details = cause instanceof ApiError ? cause.details : undefined
  const backup =
    details && typeof details === 'object' && 'backup' in details && typeof details.backup === 'string'
      ? details.backup
      : ''
  return `${apiErrorText(cause)}${backup ? `；备份位置：${backup}` : ''}；请刷新核对，勿直接重试。`
}
function visible(block: HistoryBlock) {
  return (
    mode.value === 'all' ||
    (mode.value === 'dialogue' && ['text', 'image'].includes(block.kind)) ||
    (mode.value === 'changes' &&
      (block.kind === 'diff' || (block.kind === 'tool_call' && /edit|write|patch/i.test(block.name ?? ''))))
  )
}
function loadList(refresh = false) {
  if (!auth.isAuthenticated) return
  error.value = ''
  return historyReads.run(
    signal =>
      localHistory.list(props.agent, signal, {
        query: props.globalQuery,
        project: project.value,
        offset: listOffset.value,
        refresh
      }),
    result => {
      sessions.value = result.sessions
      sources.value = result.sources
      projects.value = result.projects
      total.value = result.total
      if (refresh) emit('changed')
      if (listOffset.value >= result.total && listOffset.value > 0) {
        listOffset.value = (listPages.value - 1) * HISTORY_LIST_PAGE_SIZE
        void loadList()
      }
    },
    report
  )
}
function changePage(pageNumber: number) {
  listOffset.value = (pageNumber - 1) * HISTORY_LIST_PAGE_SIZE
  void loadList()
  window.scrollTo({ top: 0, behavior: 'instant' })
}
function removeSession(session: LocalSession) {
  if (deleting.value || pending.value) return
  error.value = ''
  return deletions.run(
    signal => localHistory.previewDelete(session.key, signal),
    preview => {
      askConfirm({
        title: '安全删除本机会话',
        message: `将移除「${session.title}」的以下数据：\n${preview.targets.join('\n')}\n\n${preview.message}`,
        confirmText: '已停止会话，备份并删除',
        confirmColor: 'error',
        action: () => {
          error.value = ''
          const agent = props.agent
          return deletions.run(
            signal => localHistory.remove(session.key, preview.token, signal),
            async result => {
              deleteResult.value = result
              if (selected.value?.key === session.key) close()
              if (props.agent === agent) await loadList(true)
              else emit('changed')
            },
            cause => {
              if (selected.value?.key === session.key) close()
              error.value = deletionError(cause)
              emit('changed')
            }
          )
        }
      })
    },
    report
  )
}
function undoDelete() {
  const token = deleteResult.value?.undo
  if (!token || deleting.value) return
  return deletions.run(
    signal => localHistory.restore(token, signal),
    async result => {
      deleteResult.value = result
      await loadList(true)
    },
    cause => {
      error.value = deletionError(cause)
      if (cause instanceof ApiError && cause.committed && deleteResult.value) deleteResult.value.undo = undefined
    }
  )
}
function loadPage(offset: number, background = false) {
  if (!selected.value || (background && loading.value)) return
  const key = selected.value.key,
    position = reader.value?.scrollTop ?? 0
  return historyReads.run(
    signal => localHistory.messages(key, offset, signal),
    async (result, signal) => {
      if (selected.value?.key !== key) return
      const previous = page.value
      if (background && previous) {
        newMessages.value = Math.max(0, result.total - previous.total)
        changed.value = previous.revision !== result.revision
        if (previous.revision === result.revision) return
        if (!following.value) return
      }
      if (previous && previous.revision !== result.revision) {
        matches.value = []
        searchNotice.value = ''
        matchPosition.value = -1
      }
      page.value = result
      selected.value = result.session
      error.value = ''
      changed.value = false
      newMessages.value = 0
      await nextTick()
      if (!signal.aborted && reader.value)
        reader.value.scrollTop = following.value ? reader.value.scrollHeight : position
    },
    report,
    background
  )
}
function schedule() {
  clearTimeout(timer)
  timer = setTimeout(async () => {
    if (selected.value && document.visibilityState === 'visible' && auth.isAuthenticated)
      await loadPage(following.value ? -1 : (page.value?.offset ?? -1), true)
    if (selected.value) schedule()
  }, 5000)
}
let originKey = ''
function open(session: LocalSession) {
  originKey = session.key
  listScroll = window.scrollY
  turnQuery.value = ''
  turnPage.value = 1
  search.value = ''
  searchNotice.value = ''
  matches.value = []
  selected.value = session
  page.value = undefined
  following.value = true
  newMessages.value = 0
  changed.value = false
  void loadPage(-1)
  schedule()
  window.scrollTo({ top: 0, behavior: 'instant' })
}
function close(restoreScroll = false) {
  const hadSelection = Boolean(selected.value)
  historyReads.invalidate()
  searches.invalidate()
  clearTimeout(timer)
  selected.value = undefined
  page.value = undefined
  matches.value = []
  search.value = ''
  searchNotice.value = ''
  error.value = ''
  changed.value = false
  if (hadSelection && restoreScroll)
    void nextTick(() => {
      if (!selected.value) {
        document
          .querySelector<HTMLElement>(`[data-session-key="${CSS.escape(originKey)}"]`)
          ?.focus({ preventScroll: true })
        window.scrollTo({ top: listScroll, behavior: 'instant' })
      }
    })
}
function onScroll() {
  const element = reader.value
  if (
    element &&
    (element.scrollHeight - element.scrollTop - element.clientHeight >= 80 ||
      (page.value?.offset ?? 0) + (page.value?.messages.length ?? 0) < (page.value?.total ?? 0))
  )
    following.value = false
}
async function latest() {
  following.value = true
  newMessages.value = 0
  await loadPage(-1)
}
async function previous() {
  following.value = false
  await loadPage(Math.max(0, (page.value?.offset ?? 0) - 60))
  if (reader.value) reader.value.scrollTop = 0
}
async function next() {
  following.value = false
  await loadPage((page.value?.offset ?? 0) + 60)
  if (reader.value) reader.value.scrollTop = 0
}
async function jump(index: number) {
  const key = selected.value?.key
  if (!key) return
  following.value = false
  mode.value = 'all'
  if (!page.value || index < page.value.offset || index >= page.value.offset + page.value.messages.length)
    await loadPage(Math.floor(index / 60) * 60)
  await nextTick()
  if (selected.value?.key === key)
    document.getElementById(`history-message-${index}`)?.scrollIntoView({ block: 'nearest' })
}
function find() {
  if (!selected.value || !search.value.trim()) return
  searchNotice.value = ''
  error.value = ''
  const key = selected.value.key
  return searches.run(
    signal => localHistory.search(key, search.value.trim(), signal),
    async (result, signal) => {
      if (selected.value?.key !== key) return
      if (page.value?.revision !== result.revision) {
        await loadPage(page.value?.offset ?? 0)
        if (signal.aborted || selected.value?.key !== key) return
        if (page.value?.revision !== result.revision) throw new Error('会话在搜索期间发生变化，请重新查找')
      }
      matches.value = result.matches
      truncated.value = result.truncated
      matchPosition.value = -1
      if (result.matches.length) await jumpMatch(1)
      else searchNotice.value = '此会话中未找到匹配内容'
    },
    report
  )
}
async function jumpMatch(direction: number) {
  if (!matches.value.length) return
  matchPosition.value = (matchPosition.value + direction + matches.value.length) % matches.value.length
  const match = matches.value[matchPosition.value]
  if (match) {
    await jump(match.index)
    await nextTick()
    reader.value
      ?.querySelector<HTMLElement>('[data-history-hit]')
      ?.scrollIntoView({ block: 'center', behavior: 'instant' })
  }
}
function clearList() {
  sessions.value = []
  sources.value = []
  projects.value = {}
  total.value = 0
  openedGroups.value = {}
}
const sourceFilters = props.filters ?? new Map<string, LocalHistoryFilters>()
const generation = auth.generation
function rememberSource(agent: string, query?: string) {
  if (generation === auth.generation) {
    sourceFilters.set(agent, { project: project.value, grouping: grouping.value, offset: listOffset.value, query })
  }
}
let restoringSource = false
function restoreSource() {
  const saved = sourceFilters.get(props.agent)
  grouping.value = saved?.grouping ?? 'project'
  restoringSource = true
  project.value = saved?.project ?? ''
  restoringSource = false
  listOffset.value = saved && saved.query === props.globalQuery ? saved.offset : 0
  void loadList()
}
watch(
  () => [props.agent, props.globalQuery] as const,
  (_, [previous, oldQuery]) => {
    rememberSource(previous, oldQuery)
    close()
    cancelConfirm()
    deleteResult.value = undefined
    clearList()
    restoreSource()
  }
)
watch(
  project,
  () => {
    if (restoringSource) return
    listOffset.value = 0
    openedGroups.value = {}
    void loadList()
  },
  { flush: 'sync' }
)
watch(grouping, () => {
  openedGroups.value = {}
})
watch(turnQuery, () => {
  turnPage.value = 1
})
watch(search, () => {
  searches.invalidate()
  matches.value = []
  matchPosition.value = -1
  searchNotice.value = ''
})
watch(turnPages, value => {
  turnPage.value = Math.min(turnPage.value, value)
})
watch(
  () => auth.requestSignal,
  () => {
    sourceFilters.clear()
    close()
    deletions.invalidate()
    deleteResult.value = undefined
    cancelConfirm()
    clearList()
  }
)
onBeforeRouteLeave(() => !deleting.value)
onBeforeRouteUpdate(() => !deleting.value)
onMounted(restoreSource)
onUnmounted(() => {
  clearTimeout(timer)
  rememberSource(props.agent, props.globalQuery)
})
</script>
