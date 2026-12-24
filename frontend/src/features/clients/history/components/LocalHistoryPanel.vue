<template>
  <section class="space-y-4" aria-label="本机会话">
    <UiAlert v-if="deleting" type="info" role="status">{{
      pending ? '正在删除会话，请等待完成后再切换页面。' : '正在读取删除预览…'
    }}</UiAlert>
    <HistorySessionList
      v-if="!selected"
      v-model:grouping="grouping"
      v-model:opened-groups="openedGroups"
      :project="project"
      :has-search="Boolean(globalQuery)"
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
      @update:project="onProjectChange"
      @clear-filters="clearFilters"
      @refresh="loadList(true)"
      @open="open"
      @remove="removeSession"
      @update:page="changePage"
    />
    <HistoryReader
      v-else
      :key="selected.key"
      :session="selected"
      :deleting="deleting"
      :delete-error="error"
      @close="close(true)"
      @remove="removeSession"
    />
    <UiAlert v-if="deleteResult" type="info">{{ deleteResult.message }}</UiAlert>
    <ConfirmDialog v-bind="confirmDialog" />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, toRef, watch } from 'vue'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import type { HistorySource, HistoryDeleteResult, LocalAgent, LocalSession } from '@/types/agent-history'
import { HISTORY_LIST_PAGE_SIZE, HISTORY_REFRESH_MS, localHistory } from '@/api/local-sessions'
import HistoryReader from '@/features/clients/history/components/HistoryReader.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import HistorySessionList from '@/features/clients/history/components/HistorySessionList.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { apiErrorText } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useAuthStore } from '@/shared/stores/auth'

export interface LocalHistoryFilters {
  project: string
  grouping: string
  offset: number
  query?: string
}
const props = defineProps<{ agent: LocalAgent; globalQuery?: string; filters?: Map<string, LocalHistoryFilters> }>()
const emit = defineEmits<{ changed: []; readingChange: [reading: boolean]; clearSearch: [] }>()
const auth = useAuthStore()
const { pending, askConfirm, dialog: confirmDialog, cancelConfirm } = useConfirm()
const deleting = ref(false)
const deleteResult = ref<HistoryDeleteResult>()
const sessions = ref<LocalSession[]>([])
const sources = ref<HistorySource[]>([])
const selected = ref<LocalSession>()
const grouping = ref('project')
const error = ref('')
const loading = ref(false)
const openedGroups = ref<Record<string, boolean>>({}),
  projects = ref<Record<string, number>>({}),
  project = ref(''),
  total = ref(0),
  listOffset = ref(0)
const listPage = computed(() => Math.floor(listOffset.value / HISTORY_LIST_PAGE_SIZE) + 1),
  listPages = computed(() => Math.max(1, Math.ceil(total.value / HISTORY_LIST_PAGE_SIZE)))
const historyReads = useLatestLoad(loading)
const deletions = useLatestLoad(deleting)
const report = (cause: unknown) => {
  error.value = apiErrorText(cause)
}
let listScroll = 0

function deleteMessage(preview: { message: string; targets: string[] }) {
  const targets = preview.targets.slice(0, 6)
  if (preview.targets.length > targets.length) targets.push(`… 共 ${preview.targets.length} 项`)
  return [preview.message, ...targets].join('\n')
}

function loadList(refresh = false, background = false) {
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
    report,
    background
  )
}
const poll = useAutoRefresh(
  () => {
    if (!selected.value && !deleting.value && !pending.value && !error.value) return loadList(true, true)
  },
  toRef(historyReads.inFlight),
  HISTORY_REFRESH_MS
)
function changePage(pageNumber: number) {
  listOffset.value = (pageNumber - 1) * HISTORY_LIST_PAGE_SIZE
  void loadList()
  window.scrollTo({ top: 0, behavior: 'instant' })
}
function removeSession(session: LocalSession) {
  if (deleting.value || pending.value) return
  error.value = ''
  deleteResult.value = undefined
  return deletions.run(
    signal => localHistory.previewDelete(session.key, signal),
    preview => {
      askConfirm({
        title: '删除本机会话',
        message: deleteMessage(preview),
        confirmText: '删除',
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
              error.value = `${apiErrorText(cause)}。请刷新核对删除结果，勿直接重试。`
              emit('changed')
            }
          )
        }
      })
    },
    report
  )
}
function open(session: LocalSession) {
  if (deleting.value || pending.value) return
  listScroll = window.scrollY
  historyReads.invalidate()
  error.value = ''
  deleteResult.value = undefined
  selected.value = session
  emit('readingChange', true)
  window.scrollTo({ top: 0, behavior: 'instant' })
}
function close(restoreScroll = false) {
  const originKey = selected.value?.key
  historyReads.invalidate()
  selected.value = undefined
  error.value = ''
  if (originKey) emit('readingChange', false)
  if (originKey && restoreScroll)
    void nextTick(() => {
      if (!selected.value) {
        document
          .querySelector<HTMLElement>(`[data-session-key="${CSS.escape(originKey)}"]`)
          ?.focus({ preventScroll: true })
        window.scrollTo({ top: listScroll, behavior: 'instant' })
      }
    })
}
function clearFilters() {
  if (props.globalQuery) {
    project.value = ''
    emit('clearSearch')
  } else onProjectChange('')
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
function restoreSource() {
  const saved = sourceFilters.get(props.agent)
  grouping.value = saved?.grouping ?? 'project'
  project.value = saved?.project ?? ''
  listOffset.value = saved && saved.query === props.globalQuery ? saved.offset : 0
  void loadList()
}
function onProjectChange(value: string) {
  if (value === project.value) return
  project.value = value
  listOffset.value = 0
  openedGroups.value = {}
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
watch(grouping, () => {
  openedGroups.value = {}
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
  },
  { flush: 'sync' }
)
onBeforeRouteLeave(() => !deleting.value)
onBeforeRouteUpdate(() => !deleting.value)
onMounted(() => {
  restoreSource()
  poll.start()
})
onUnmounted(() => {
  rememberSource(props.agent, props.globalQuery)
})
</script>
