<template>
  <div class="flex flex-wrap items-center gap-3">
    <UiSelect v-model="project" label="项目目录" :items="projectOptions" class="min-w-60 flex-1" />
    <UiToggleGroup v-model="grouping"
      ><UiButton value="project">按项目</UiButton><UiButton value="time">按时间</UiButton></UiToggleGroup
    >
    <UiButton variant="tonal" :loading="loading" @click="emit('refresh')">刷新</UiButton>
    <span class="text-sm text-muted-foreground" role="status"
      >共 {{ total }} 个会话 · 每页 {{ HISTORY_LIST_PAGE_SIZE }} 个</span
    >
  </div>
  <p class="text-xs text-muted-foreground">读取运行网关所在主机的客户端本地历史；使用容器部署时需挂载对应目录。</p>
  <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
  <details v-if="sources.length" class="rounded-control border border-border p-3 text-sm">
    <summary class="cursor-pointer">
      数据来源<span v-if="sourceErrors"> · {{ sourceErrors }} 项问题</span>
    </summary>
    <div v-for="source in sources" :key="source.path" class="mt-2 break-all">
      <span>{{ source.path }} · {{ source.exists ? '已发现' : '不存在或不可读' }}</span>
      <p v-for="(notice, index) in source.errors" :key="index" class="text-destructive">{{ notice }}</p>
      <p v-if="source.errorCount > source.errors.length" class="text-muted-foreground">
        另有 {{ source.errorCount - source.errors.length }} 项问题，详情仅保留前 32 项。
      </p>
    </div>
  </details>
  <div
    v-if="loading && !sessions.length"
    class="rounded-card border border-border bg-card p-8 text-center text-muted-foreground"
    role="status"
  >
    正在读取会话摘要，首次扫描可能需要片刻…
  </div>
  <div
    v-if="!loading && !error && !sessions.length"
    class="rounded-card border border-border bg-card p-8 text-center text-muted-foreground"
  >
    没有匹配的本机会话
  </div>
  <div v-if="pages > 1" class="flex flex-wrap items-center justify-between gap-3 text-sm">
    <span>第 {{ offset + 1 }}–{{ Math.min(offset + sessions.length, total) }} 个会话，共 {{ total }} 个</span>
    <UiPagination v-model="page" :length="pages" :disabled="loading" aria-label="本机会话列表顶部分页" />
  </div>
  <div v-for="group in groups" :key="group.name" class="overflow-hidden rounded-card border border-border">
    <details :open="groupOpen(group.name)" class="group/history" @toggle="rememberGroup(group.name, $event)">
      <summary class="flex cursor-pointer items-center justify-between gap-3 bg-muted/50 px-4 py-3 font-medium">
        <span class="min-w-0 truncate" :title="group.name">{{ group.name }}</span><span
          class="shrink-0 text-sm text-muted-foreground"
          >本页 {{ group.items.length }} 个<span v-if="grouping === 'project'">
            · 项目共 {{ projects[group.project] ?? group.items.length }} 个</span
          ></span
        >
      </summary>
      <article
        v-for="session in group.items"
        :key="session.key"
        class="flex flex-wrap items-center gap-3 border-t border-border bg-card px-4 py-3 hover:bg-muted/30"
      >
        <button
          type="button"
          class="min-w-40 flex-1 rounded-control text-left focus-visible:outline-2 focus-visible:outline-ring"
          :data-session-key="session.key"
          @click="emit('open', session)"
        >
          <strong class="block truncate">{{ session.title }}</strong><span
            class="mt-1 block truncate text-sm text-muted-foreground"
            >{{ session.summary || session.project || session.id }}</span
          ><span class="mt-2 block font-mono text-xs text-muted-foreground"
            >{{ session.id }} · {{ formatShortDateTime(session.updated) }}</span
          >
        </button>
        <div class="flex shrink-0 flex-wrap items-center gap-1">
          <UiButton
            v-if="session.resume"
            size="small"
            variant="text"
            @click="copyText(session.resume, '恢复命令已复制')"
            >复制恢复命令</UiButton
          ><UiButton
            v-else
            size="small"
            variant="text"
            :title="session.resumeReason"
            @click="copyText(session.id, '会话 ID 已复制')"
            >复制会话 ID</UiButton
          ><UiButton size="small" variant="text" @click="emit('open', session)">阅读</UiButton
          ><UiButton size="small" variant="text" color="error" :disabled="deleting" @click="emit('remove', session)"
            >安全删除</UiButton
          >
        </div>
      </article>
    </details>
  </div>
  <div v-if="pages > 1" class="flex justify-end">
    <UiPagination v-model="page" :length="pages" :disabled="loading" aria-label="本机会话列表底部分页" />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { LocalSession, HistorySource } from '@/types/agent-history'
import { HISTORY_LIST_PAGE_SIZE } from '@/features/clients/history/service'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { formatDateTime, formatShortDateTime } from '@/shared/utils/datetime'
import { useClipboard } from '@/shared/composables/useClipboard'
import UiPagination from '@/shared/ui/data/Pagination.vue'

const props = defineProps<{
  sessions: LocalSession[]
  sources: HistorySource[]
  projects: Record<string, number>
  loading: boolean
  deleting: boolean
  error: string
  total: number
  offset: number
  pages: number
}>()
const page = defineModel<number>('page', { required: true })
const project = defineModel<string>('project', { required: true })
const grouping = defineModel<string>('grouping', { required: true })
const openedGroups = defineModel<Record<string, boolean>>('openedGroups', { required: true })
const emit = defineEmits<{
  refresh: []
  open: [session: LocalSession]
  remove: [session: LocalSession]
}>()
const { copyText } = useClipboard()

const projectOptions = computed(() => [
  { title: '全部项目', value: '' },
  ...Object.entries(props.projects)
    .filter(([path]) => path)
    .map(([path, count]) => ({ title: `${path} · ${count}`, value: path }))
])
const sourceErrors = computed(() =>
  props.sources.reduce((sum, source) => sum + Math.max(source.errorCount, source.errors.length), 0)
)
const groups = computed(() => {
  const result = new Map<string, LocalSession[]>()
  for (const session of props.sessions) {
    const name =
      grouping.value === 'project'
        ? session.project || '未记录项目目录'
        : formatDateTime(session.updated).split(' ')[0] || '未知日期'
    const items = result.get(name) ?? []
    items.push(session)
    result.set(name, items)
  }
  return [...result].map(([name, items]) => ({ name, items, project: items[0]?.project ?? '' }))
})
function groupOpen(name: string) {
  return openedGroups.value[name] ?? true
}
function rememberGroup(name: string, event: Event) {
  openedGroups.value[name] = (event.target as HTMLDetailsElement).open
}
</script>
