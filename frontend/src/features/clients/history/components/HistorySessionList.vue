<template>
  <div class="panel-surface p-3">
    <div class="flex flex-wrap items-center gap-2.5">
      <UiSelect
        :model-value="project"
        aria-label="项目目录"
        placeholder="全部项目"
        prepend-inner-icon="mdi-folder-open"
        :items="projectOptions"
        searchable
        clearable
        class="min-w-48 flex-1"
        @update:model-value="project = $event ?? ''"
      />
      <UiToggleGroup v-model="grouping" aria-label="会话分组">
        <UiButton value="project" size="x-small">按项目</UiButton>
        <UiButton value="time" size="x-small">按时间</UiButton>
      </UiToggleGroup>
      <UiButton variant="tonal" color="primary" prepend-icon="mdi-refresh" :loading="loading" @click="emit('refresh')"
        >刷新</UiButton
      >
      <UiButton
        v-if="sources.length"
        variant="text"
        size="small"
        prepend-icon="mdi-database"
        :aria-expanded="isSourceOpen"
        @click="isSourceOpen = !isSourceOpen"
      >
        数据来源
        <UiBadge v-if="sourceErrors" color="warning" size="x-small">{{ sourceErrors }} 项问题</UiBadge>
        <Icon :icon="isSourceOpen ? 'mdi-chevron-up' : 'mdi-chevron-down'" size="small" />
      </UiButton>
      <span class="text-xs tabular-nums text-muted-foreground" role="status">
        <template v-if="pages > 1 && sessions.length">第 {{ offset + 1 }}–{{ offset + sessions.length }} 个 · </template
        >共 {{ total }} 个会话
      </span>
    </div>
    <div v-if="isSourceOpen" class="mt-3 space-y-2 border-t border-border pt-3 text-sm">
      <div v-for="source in sources" :key="source.path" class="[overflow-wrap:anywhere]">
        <span :class="source.exists ? 'text-muted-foreground' : 'text-warning'">
          {{ source.path }} · {{ source.exists ? '已发现' : '不存在或不可读' }}
        </span>
        <p v-for="(notice, index) in source.errors" :key="index" class="text-destructive">{{ notice }}</p>
        <p v-if="source.errorCount > source.errors.length" class="text-muted-foreground">
          另有 {{ source.errorCount - source.errors.length }} 项问题
        </p>
      </div>
    </div>
  </div>
  <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
  <div
    v-if="loading && !sessions.length"
    class="panel-surface flex items-center justify-center gap-2 p-8 text-muted-foreground"
    role="status"
  >
    <Icon icon="mdi-loading" class="motion-safe:animate-spin" /> 正在读取本机会话…
  </div>
  <div
    v-else-if="!error && !sessions.length"
    class="panel-surface flex flex-col items-center gap-3 p-8 text-sm text-muted-foreground"
  >
    <Icon icon="mdi-text-box-search-outline" size="x-large" />
    <p>{{ project || hasSearch ? '没有匹配的本机会话' : '此来源暂无会话' }}</p>
    <p v-if="sourceErrors">请展开「数据来源」检查目录和读取权限。</p>
    <UiButton
      v-if="project || hasSearch"
      variant="tonal"
      prepend-icon="mdi-filter-remove-outline"
      @click="emit('clearFilters')"
      >清除筛选</UiButton
    >
    <UiButton v-else variant="tonal" prepend-icon="mdi-refresh" @click="emit('refresh')">重新读取</UiButton>
  </div>

  <section v-for="group in groups" :key="group.name" class="panel-surface overflow-hidden">
    <button
      type="button"
      class="flex w-full items-center gap-2 bg-muted/40 px-4 py-3 text-left text-sm font-medium hover:bg-muted/70"
      :aria-expanded="groupOpen(group.name)"
      @click="toggleGroup(group.name)"
    >
      <Icon
        icon="mdi-chevron-right"
        size="small"
        class="motion-safe:transition-transform"
        :class="{ 'rotate-90': groupOpen(group.name) }"
      />
      <Icon
        :icon="grouping === 'project' ? 'mdi-folder-open' : 'mdi-clock-outline'"
        class="text-primary"
        size="small"
      />
      <span class="min-w-0 flex-1 truncate" :title="group.name">{{ group.name }}</span>
      <UiBadge size="x-small">
        本页 {{ group.items.length }} 个
        <template v-if="grouping === 'project' && projects[group.project] > group.items.length">
          · 共 {{ projects[group.project] }} 个
        </template>
      </UiBadge>
    </button>
    <div v-if="groupOpen(group.name)">
      <article
        v-for="session in group.items"
        :key="session.key"
        class="flex flex-wrap items-center gap-2 border-t border-border px-4 py-3 hover:bg-muted/30"
      >
        <button
          type="button"
          class="min-w-0 flex-1 basis-44 rounded-control text-left focus-visible:outline-2 focus-visible:outline-ring"
          :data-session-key="session.key"
          @click="emit('open', session)"
        >
          <strong class="block truncate text-sm font-semibold" :title="session.title">{{
            session.title || session.id
          }}</strong>
          <span class="mt-1 line-clamp-2 text-sm text-muted-foreground [overflow-wrap:anywhere]">{{
            session.summary || session.project || session.id
          }}</span>
          <span class="mt-2 flex items-center gap-2 text-xs text-muted-foreground">
            <span class="max-w-40 truncate rounded-badge bg-muted px-1.5 py-0.5 font-mono" :title="session.id">{{
              session.id
            }}</span>
            <span v-if="session.updated" class="shrink-0 tabular-nums">{{ formatShortDateTime(session.updated) }}</span>
          </span>
        </button>
        <div class="ml-auto flex items-center gap-1">
          <UiButton
            icon="mdi-content-copy"
            size="small"
            variant="text"
            :aria-label="session.resume ? '复制恢复命令' : '复制会话 ID'"
            :title="session.resume ? '复制恢复命令' : session.resumeReason || '复制会话 ID'"
            @click="copyText(session.resume || session.id, session.resume ? '恢复命令已复制' : '会话 ID 已复制')"
          />
          <UiButton
            icon="mdi-eye-outline"
            size="small"
            color="primary"
            variant="tonal"
            title="阅读"
            aria-label="阅读"
            @click="emit('open', session)"
          />
          <UiButton
            icon="mdi-delete"
            size="small"
            variant="text"
            color="error"
            title="删除"
            aria-label="删除"
            :disabled="deleting"
            @click="emit('remove', session)"
          />
        </div>
      </article>
    </div>
  </section>
  <div v-if="pages > 1" class="flex justify-end">
    <UiPagination v-model="page" :length="pages" :disabled="loading" aria-label="本机会话列表分页" />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { LocalSession, HistorySource } from '@/types/agent-history'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { formatDate, formatShortDateTime } from '@/shared/utils/datetime'
import { useClipboard } from '@/shared/composables/useClipboard'
import UiPagination from '@/shared/ui/data/Pagination.vue'

const props = defineProps<{
  sessions: LocalSession[]
  sources: HistorySource[]
  projects: Record<string, number>
  hasSearch: boolean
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
  clearFilters: []
  open: [session: LocalSession]
  remove: [session: LocalSession]
}>()
const { copyText } = useClipboard()

const isSourceOpen = ref(false)
const projectOptions = computed(() => [
  { title: '全部项目', value: '' },
  ...Object.entries(props.projects)
    .filter(([path]) => path)
    .map(([path, count]) => ({ title: `${path} · ${count}`, value: path }))
])
const sourceErrors = computed(() =>
  props.sources.reduce(
    (sum, source) => sum + Math.max(source.errorCount, source.errors.length, source.exists ? 0 : 1),
    0
  )
)
const groups = computed(() => {
  const result = new Map<string, LocalSession[]>()
  for (const session of props.sessions) {
    const name =
      grouping.value === 'project'
        ? session.project || '未记录项目目录'
        : session.updated
          ? formatDate(session.updated)
          : '未知日期'
    const items = result.get(name) ?? []
    items.push(session)
    result.set(name, items)
  }
  return [...result].map(([name, items]) => ({ name, items, project: items[0]?.project ?? '' }))
})
function groupOpen(name: string) {
  return openedGroups.value[name] !== false
}
function toggleGroup(name: string) {
  openedGroups.value = { ...openedGroups.value, [name]: !groupOpen(name) }
}
</script>
