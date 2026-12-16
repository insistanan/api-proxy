<template>
  <div class="mcp-page">
    <DraftGuard :dirty="dirty || !!(editor?.dialogOpen && editor.formDirty)" :busy="saving || loading" guard-updates />
    <div :class="!embedded && 'mcp-header-sticky'">
      <PageHeader
        :compact="embedded"
        title="MCP"
        description="集中管理工具服务器，按客户端启用与分发。开关自动保存，内容编辑后需点击保存。"
      >
        <UiBadge v-if="dirty" color="warning" size="small" label>有未保存的修改</UiBadge>
        <ExtensionTransfer scope="mcp" :disabled="dirty || saving || loading" @restored="loadList" />
        <UiButton
          variant="outlined"
          size="small"
          prepend-icon="mdi-refresh"
          :loading="loading"
          :disabled="saving"
          @click="reloadList"
          >刷新</UiButton
        >
        <UiButton
          variant="tonal"
          size="small"
          prepend-icon="mdi-plus"
          :disabled="!editable"
          @click="editor?.openCreate()"
          >新增 MCP</UiButton
        >
        <UiButton
          color="primary"
          size="small"
          prepend-icon="mdi-content-save"
          :disabled="!editable || (!dirty && !needsSync)"
          :loading="saving"
          @click="saveList"
          >{{ dirty ? '保存' : needsSync ? '重新分发' : '保存' }}</UiButton
        >
      </PageHeader>
    </div>

    <UiAlert v-if="loadError" type="error" class="mb-5" closable @click:close="loadError = ''">{{ loadError }}</UiAlert>
    <UiAlert v-if="saveError" type="error" class="mb-5" closable @click:close="saveError = ''">{{ saveError }}</UiAlert>
    <UiAlert v-if="toggleNotice" type="success" class="mb-5" closable @click:close="toggleNotice = ''">{{
      toggleNotice
    }}</UiAlert>
    <McpAgentStatus v-model="saveResults" :agent-statuses="agentStatuses" />

    <div class="list-toolbar mb-4" role="search" aria-label="筛选 MCP">
      <UiInput
        v-model="search"
        class="mcp-search"
        label="搜索名称、命令或地址"
        prepend-inner-icon="mdi-magnify"
        clearable
        hide-details
        density="compact"
      />
      <span class="text-sm text-muted-foreground" aria-live="polite"
        >显示 {{ tableRows.length }} 项 · {{ servers.length }} 个已管理 · {{ discoveredRows.length }} 个从应用发现</span
      >
      <span class="flex-1"></span>
      <span class="text-xs text-muted-foreground">开关自动保存 · 内容编辑后保存</span>
    </div>
    <AISearchPanel
      v-if="loaded"
      v-model:selected-ids="aiSelectedIds"
      scope="MCP"
      :items="aiItems"
      :searcher="aiApi.search"
      class="mb-4"
    />

    <UiProgress v-if="loading" indeterminate color="primary" class="mb-4" />

    <UiCard class="mcp-list-card">
      <UiTable>
        <thead>
          <tr>
            <th class="server-column">名称 / 命令或地址</th>
            <th v-for="agent in AGENT_OPTIONS" :key="agent.key" class="text-center agent-column">
              <div>{{ agent.label }}</div>
              <div class="text-xs text-muted-foreground mt-1">{{ activeLabel(agent.key) }}</div>
              <div v-if="dirty" class="text-xs text-primary">{{ draftCount(agent.key) }} 个已选</div>
            </th>
            <th class="text-right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && !tableRows.length">
            <td :colspan="AGENT_OPTIONS.length + 2" class="text-center text-muted-foreground py-10">
              {{
                !loaded
                  ? '列表未加载，请刷新重试'
                  : search || aiSelectedIds !== null
                    ? '没有匹配的 MCP'
                    : '未发现 MCP，可点击“新增 MCP”添加'
              }}
            </td>
          </tr>
          <tr v-for="row in tableRows" :key="row.key" :class="{ 'discovered-row': row.discovery }">
            <td class="server-cell">
              <McpServerInfo :row="row" :drift="!!row.server && hasDrift(row.server)" />
            </td>
            <td v-for="agent in AGENT_OPTIONS" :key="agent.key" class="text-center">
              <UiButton
                v-if="row.server"
                v-bind="toggleButtonProps(row.server, agent, row.name)"
                variant="text"
                @click="toggleServer(row.server, agent.key, !actualEnabled(row.server, agent.key))"
              />
              <span v-else class="text-xs text-muted-foreground">{{
                row.discovery?.sources.includes(agent.key) ? '无法识别' : '—'
              }}</span>
              <p
                v-if="row.server && toggleBlockReason(row.server, agent.key)"
                class="mt-1 max-w-44 break-words text-xs text-warning"
              >
                {{ toggleBlockReason(row.server, agent.key) }}
              </p>
            </td>
            <td class="text-right whitespace-nowrap">
              <TooltipButton
                text="编辑"
                icon="mdi-pencil"
                :aria-label="`编辑 ${row.name}`"
                :disabled="!editable || !row.server"
                @click="editable && editor?.openEdit(row)"
              />
              <TooltipButton
                text="删除"
                icon="mdi-delete"
                color="error"
                :aria-label="`删除 ${row.name}`"
                :disabled="!editable || !row.server"
                @click="confirmDelete(row)"
              />
            </td>
          </tr>
        </tbody>
      </UiTable>
    </UiCard>

    <McpServerEditor :key="auth.generation" ref="editor" :servers="servers" :apply-draft="applyDraft" />
    <ConfirmDialog
      v-model="deleteDialog"
      title="删除 MCP"
      :message="`将删除「${deletingServer?.name || ''}」${deletingSource ? `（来源：${sourceLabels(deletingSource.sources)}）` : ''}。点击页面「保存」后，会从对应应用中移除配置并清理停用记录。`"
      confirm-text="删除"
      @confirm="deleteServer"
    />
    <ConfirmDialog v-bind="confirmDialog" />
  </div>
</template>

<script setup lang="ts">
import { useSearchReturn } from '@/shared/composables/useSearchReturn'
import { ExtensionTransfer } from '@/features/extensions'
defineProps<{ embedded?: boolean }>()
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import AISearchPanel from '@/shared/components/ai/AISearchPanel.vue'
import { aiApi } from '@/api/ai'
import { computed, onMounted, ref, watch } from 'vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { mcpApi } from '@/api/mcp'

import { useAuthStore } from '@/shared/stores/auth'
import {
  AGENT_OPTIONS,
  sourceLabels,
  toPayload,
  connectionOf,
  configForAgent,
  configKey
} from '@/features/extensions/mcp/utils/mcpForm'
import {
  discoverRows,
  sourceKey,
  withDetectedConfigs,
  type DiscoveredRow
} from '@/features/extensions/mcp/utils/mcpDiscovery'
import { buildMcpRows, filterMcpRows, mcpSearchItem, type McpTableRow } from '@/features/extensions/mcp/utils/mcpTable'
import type { AgentResult, AgentStatus, DetectedMcpServer, McpAdoption, McpAgentKey, McpServer } from '@/types'
import McpAgentStatus from '@/features/extensions/mcp/components/McpAgentStatus.vue'
import McpServerInfo from '@/features/extensions/mcp/components/McpServerInfo.vue'
import McpServerEditor from '@/features/extensions/mcp/components/McpServerEditor.vue'
import { toggleKey, useMcpDeployment } from '@/features/extensions/mcp/composables/useMcpDeployment'

const { askConfirm, dialog: confirmDialog, cancelConfirm } = useConfirm()
const auth = useAuthStore()
const editor = ref<InstanceType<typeof McpServerEditor>>()
const loading = ref(false)
const saving = ref(false)
const listReads = useLatestLoad(loading),
  writes = useLatestLoad(saving)
// 只有成功读取到 revision 后才允许编辑与保存；没有可信版本号时提交会绕过冲突检测。
const loaded = ref(false)
const loadError = ref('')
const saveError = ref('')
const revision = ref('')
// 最近一次服务端确认的列表（规范化后），用于判断草稿是否有未保存修改。
const baseline = ref<McpServer[]>([])
// 草稿列表：增删改只作用于此，点击保存后才通过 PUT 整份提交。
const servers = ref<McpServer[]>([])
const aiSelectedIds = ref<string[] | null>(null)
const agentStatuses = ref<AgentStatus[]>([])
const saveResults = ref<AgentResult[] | null>(null)
const deleteDialog = ref(false)
const deletingIndex = ref<number | null>(null)
const search = ref<string | null>('')
const detected = ref<DetectedMcpServer[]>([])
const deletingSource = ref<DiscoveredRow | null>(null)
const pendingChanges = ref<McpAdoption[]>([])
const toggling = ref('')
const toggleNotice = ref('')

const editable = computed(() => loaded.value && !saving.value && !loading.value)
const dirty = computed(
  () =>
    pendingChanges.value.length > 0 ||
    JSON.stringify(servers.value.map(toPayload)) !== JSON.stringify(baseline.value.map(toPayload))
)
const deletingServer = computed(
  () =>
    deletingSource.value?.server ?? (deletingIndex.value === null ? null : (servers.value[deletingIndex.value] ?? null))
)

const discoveredRows = computed(() => discoverRows(detected.value, baseline.value, servers.value, pendingChanges.value))
const allTableRows = computed(() => buildMcpRows(servers.value, discoveredRows.value))
const aiItems = computed(() => allTableRows.value.map(mcpSearchItem))
const tableRows = computed(() => filterMcpRows(allTableRows.value, aiSelectedIds.value, search.value))
useSearchReturn(aiSelectedIds, () => {
  const previous = [search.value] as const
  search.value = ''
  return () => {
    search.value = previous[0]
  }
})
const draftCount = (agent: McpAgentKey) => servers.value.filter(server => server.agents.includes(agent)).length
const { activeLabel, detectedSources, actualEnabled, toggleBlockReason, hasDrift } = useMcpDeployment(
  detected,
  agentStatuses,
  baseline
)

const toggleButtonProps = (server: McpServer, agent: (typeof AGENT_OPTIONS)[number], name = server.name) => {
  const enabled = actualEnabled(server, agent.key)
  const blocked = toggleBlockReason(server, agent.key)
  const action = enabled ? '禁用' : '启用'
  return {
    icon: enabled ? 'mdi-checkbox-marked' : 'mdi-checkbox-blank-outline',
    color: enabled ? 'primary' : undefined,
    loading: toggling.value === toggleKey(server, agent.key),
    disabled: !editable.value || !!blocked,
    title: blocked || `${action} ${agent.label}`,
    'aria-label': `${name} 在 ${agent.label} 中${action}`,
    role: 'switch',
    'aria-checked': enabled
  }
}

// 开关只更新对应的草稿选择，不能覆盖用户对其它条目或字段的编辑。
const applyToggleToDrafts = (target: McpServer, agent: McpAgentKey, enabled: boolean) => {
  for (const draft of servers.value) {
    if (configKey(configForAgent(draft, agent)) !== configKey(target)) continue
    draft.agentConfigs = { ...draft.agentConfigs, [agent]: connectionOf(target) }
    const agents = draft.agents.filter(key => key !== agent)
    if (enabled) agents.push(agent)
    draft.agents = AGENT_OPTIONS.map(option => option.key).filter(key => agents.includes(key))
  }
}

// 开关已提交后重新读取状态；读取失败只报告，不当作开关失败。
const refreshAfterToggle = async (signal: AbortSignal, hadDrafts: boolean, previousNames: Set<string>, ok: boolean) => {
  try {
    const state = await mcpApi.getMcp(signal)
    if (signal.aborted) return
    revision.value = state.revision
    baseline.value = withDetectedConfigs(state.servers, state.detected)
    if (!hadDrafts) servers.value = baseline.value.map(toPayload)
    else {
      // 首次从发现行操作开关会登记托管条目，不能把它误判为用户删除的草稿。
      for (const item of baseline.value) {
        if (!previousNames.has(item.name) && !servers.value.some(draft => draft.name === item.name))
          servers.value.push(toPayload(item))
      }
    }
    agentStatuses.value = state.agents
    detected.value = state.detected
    // 本页开关改变了文件版本；只有原始条目仍一致时才推进草稿的来源版本。
    for (const change of pendingChanges.value) {
      const entry = detectedSources.value.bySource.get(sourceKey(change.agent, change.server.name))
      const status = state.agents.find(item => item.key === change.agent)
      if (entry?.server && status && !status.error && configKey(entry.server) === configKey(change.server))
        change.agentRevision = status.revision
    }
    if (!ok) loaded.value = false
  } catch (error) {
    if (signal.aborted) return
    loaded.value = false
    loadError.value = `开关请求已提交，但读取最新状态失败：${apiErrorText(error)}。当前草稿已保留，请刷新后再操作。`
  }
}

const toggleServer = async (server: McpServer, agent: McpAgentKey, enabled: boolean) => {
  if (!editable.value) return
  const blocked = toggleBlockReason(server, agent)
  if (blocked) {
    saveError.value = blocked
    return
  }
  const status = agentStatuses.value.find(item => item.key === agent)
  if (!status) return
  const hadDrafts = dirty.value
  const previousNames = new Set(baseline.value.map(item => item.name))
  toggling.value = toggleKey(server, agent)
  saveError.value = ''
  toggleNotice.value = ''
  return writes.run(
    async signal => {
      const target = configForAgent(server, agent)
      const result = await mcpApi.toggleMcp(
        { revision: revision.value, agentRevision: status.revision, agent, server: toPayload(target), enabled },
        signal
      )
      return { target, result }
    },
    async ({ target, result }, signal) => {
      revision.value = result.revision
      const outcome = result.agents.find(item => item.key === agent)
      if (!outcome?.ok)
        saveError.value = `${outcome?.committed ? '目标配置已写入，但收尾失败：' : ''}${outcome?.error || '后端未确认应用配置写入结果'}；请刷新核对后再操作。`
      else toggleNotice.value = `${server.name} 已在 ${status.name} 中${enabled ? '启用' : '禁用'}`
      if (outcome?.ok) applyToggleToDrafts(target, agent, enabled)
      await refreshAfterToggle(signal, hadDrafts, previousNames, !!outcome?.ok)
      if (!signal.aborted) toggling.value = ''
    },
    error => {
      toggling.value = ''
      loaded.value = false
      saveError.value = `${apiErrorText(error)}；请刷新核对后再操作，不要直接重复提交。`
    }
  )
}
const needsSync = computed(
  () => (saveResults.value?.some(result => !result.ok) ?? false) || baseline.value.some(hasDrift)
)

// 只记录用户操作过的来源及原始版本，保存时才能接管这些具体条目。
const stageChanges = (server: McpServer, replacement: string, sources?: McpAgentKey[]) => {
  const changes = pendingChanges.value.map(change => ({ ...change }))
  for (const change of changes) {
    if (change.replacement === server.name) change.replacement = replacement
  }
  for (const entry of detected.value) {
    if (
      !entry.server ||
      (sources && !sources.includes(entry.agent)) ||
      configKey(entry.server) !== configKey(configForAgent(server, entry.agent))
    )
      continue
    const existing = changes.find(change => change.agent === entry.agent && change.server.name === entry.name)
    if (existing) existing.replacement = replacement
    else {
      const status = agentStatuses.value.find(item => item.key === entry.agent)
      if (!status || status.error) throw new Error(status?.error || '无法取得来源应用版本，请刷新')
      changes.push({ agent: entry.agent, agentRevision: status.revision, server: toPayload(entry.server), replacement })
    }
  }
  pendingChanges.value = changes
}

function applyDraft(server: McpServer, index: number | null, previous?: McpServer, sources?: McpAgentKey[]) {
  if (previous) stageChanges(previous, server.name, sources)
  if (index === null) servers.value.push(server)
  else servers.value[index] = server
}

const loadList = async () => {
  if (loading.value || saving.value) return
  loaded.value = false
  loadError.value = ''
  return listReads.run(
    mcpApi.getMcp,
    data => {
      const normalized = withDetectedConfigs(data.servers, data.detected)
      revision.value = data.revision
      baseline.value = normalized
      servers.value = normalized.map(toPayload)
      agentStatuses.value = data.agents
      detected.value = data.detected
      pendingChanges.value = []
      saveResults.value = null
      loaded.value = true
    },
    error => {
      loaded.value = false
      loadError.value = apiErrorText(error)
    }
  )
}

const reloadList = async () => {
  if (saving.value || loading.value || editor.value?.dialogOpen) return
  if (!dirty.value) {
    await loadList()
    return
  }
  askConfirm({
    message: '刷新会丢弃未保存的修改，是否继续？',
    confirmText: '继续刷新',
    action: () => loadList()
  })
}

function saveList() {
  if (!editable.value || (!dirty.value && !needsSync.value)) return
  const targets = new Set(pendingChanges.value.map(change => change.agent))
  for (const server of [...baseline.value, ...servers.value]) {
    for (const agent of server.agents) targets.add(agent)
  }
  if (!targets.size) return commitList()
  askConfirm({
    message: `将按当前列表更新 ${sourceLabels([...targets])} 的 MCP 配置，同名配置会被替换，已移除的条目将停用或删除。`,
    confirmText: dirty.value ? '保存并分发' : '重新分发',
    confirmColor: 'primary',
    action: commitList
  })
}

const commitList = async () => {
  if (!editable.value || (!dirty.value && !needsSync.value)) return
  saveError.value = ''
  saveResults.value = null
  return writes.run(
    async signal => {
      const payload = servers.value.map(toPayload)
      const result = await mcpApi.saveMcp(revision.value, payload, pendingChanges.value, signal)
      return { payload, result }
    },
    async ({ payload, result }, signal) => {
      revision.value = result.revision
      baseline.value = payload
      saveResults.value = result.agents
      // 部分应用写入失败时保留原始编辑信息，防止删除操作失去重试范围。
      pendingChanges.value = pendingChanges.value.filter(
        change => !result.agents.find(agent => agent.key === change.agent)?.ok
      )
      // 仅重新读取状态，不能把读取失败误报为保存失败，也不能触发再次写入。
      try {
        const state = await mcpApi.getMcp(signal)
        if (signal.aborted) return
        agentStatuses.value = state.agents
        detected.value = state.detected
        if (result.agents.some(agent => !agent.ok)) loaded.value = false
      } catch (error) {
        if (signal.aborted) return
        loaded.value = false
        loadError.value = `列表已保存，但未能读取应用最新状态：${apiErrorText(error)}。请刷新查看。`
      }
    },
    error => {
      loaded.value = false
      // 冲突时保留用户草稿，交由用户选择刷新或更名，不自动丢弃编辑内容。
      saveError.value =
        error instanceof ApiError && error.code === 'revision_conflict'
          ? '列表已被外部修改，当前草稿已保留。请记录修改后刷新，再重新应用。'
          : `${apiErrorText(error)}；当前草稿已保留，请刷新核对，不要直接重复提交。`
    }
  )
}

const confirmDelete = (row: McpTableRow) => {
  if (!editable.value || !row.server) return
  deletingSource.value = row.discovery ?? null
  deletingIndex.value = row.discovery ? null : row.index
  deleteDialog.value = true
}

const deleteServer = () => {
  try {
    const server = deletingServer.value
    if (!server) return
    stageChanges(server, '', deletingSource.value?.sources)
    if (deletingIndex.value !== null) servers.value.splice(deletingIndex.value, 1)
    deletingIndex.value = null
    deletingSource.value = null
    deleteDialog.value = false
  } catch (error) {
    saveError.value = error instanceof Error ? error.message : '删除 MCP 草稿失败'
  }
}

onMounted(loadList)
watch(
  () => auth.generation,
  () => {
    listReads.invalidate()
    writes.invalidate()
    loaded.value = false
    loading.value = false
    saving.value = false
    toggling.value = ''
    revision.value = ''
    baseline.value = []
    servers.value = []
    agentStatuses.value = []
    detected.value = []
    pendingChanges.value = []
    saveResults.value = null
    loadError.value = ''
    saveError.value = ''
    toggleNotice.value = ''
    deleteDialog.value = false
    deletingSource.value = null
    cancelConfirm()
  }
)
</script>

<style scoped>
@reference "@/styles/index.css";

.mcp-page {
  @apply w-full;
}
.mcp-header-sticky {
  @apply relative min-w-0;
}
.list-toolbar {
  @apply flex items-center flex-wrap gap-3 rounded-card border border-border bg-card p-4;
}
.mcp-search {
  @apply [flex:0_1_400px] min-w-55;
}
.mcp-list-card {
  @apply rounded-card overflow-hidden;
}
.server-column {
  @apply w-full;
}
.agent-column {
  @apply min-w-27 whitespace-nowrap;
}
.server-cell {
  @apply pt-4! pb-4!;
}
@media (max-width: 600px) {
  .mcp-search {
    @apply [flex-basis:100%];
  }
  .agent-column {
    @apply min-w-22.5;
  }
}
</style>
