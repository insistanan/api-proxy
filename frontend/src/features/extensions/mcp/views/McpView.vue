<template>
  <div class="mcp-page">
    <DraftGuard :dirty="dirty || (dialogOpen && formDirty)" :busy="saving || loading" guard-updates />
    <div v-if="!embedded" class="mcp-header-sticky">
      <PageHeader title="MCP" description="集中管理工具服务器，按客户端启用与分发。开关自动保存，内容编辑后需点击保存。">
          <UiBadge v-if="dirty" color="warning" size="small" label>有未保存的修改</UiBadge>
          <UiButton variant="outlined" size="small" prepend-icon="mdi-refresh" :loading="loading" :disabled="saving" @click="reloadList">刷新</UiButton>
          <UiButton variant="tonal" size="small" prepend-icon="mdi-plus" :disabled="!editable" @click="openCreate">新增 MCP</UiButton>
          <UiButton color="primary" size="small" prepend-icon="mdi-content-save" :disabled="!editable || (!dirty && !needsSync)" :loading="saving" @click="saveList">{{ dirty ? '保存' : needsSync ? '重新分发' : '保存' }}</UiButton>
      </PageHeader>
    </div>
    <div v-else class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <p class="m-0 text-xs text-muted-foreground">集中管理工具服务器，按客户端启用与分发。开关自动保存，内容编辑后需点击保存。</p>
      <div class="flex flex-wrap items-center gap-2">
        <UiBadge v-if="dirty" color="warning" size="small" label>有未保存的修改</UiBadge>
        <UiButton variant="outlined" size="small" prepend-icon="mdi-refresh" :loading="loading" :disabled="saving" @click="reloadList">刷新</UiButton>
        <UiButton variant="tonal" size="small" prepend-icon="mdi-plus" :disabled="!editable" @click="openCreate">新增 MCP</UiButton>
        <UiButton color="primary" size="small" prepend-icon="mdi-content-save" :disabled="!editable || (!dirty && !needsSync)" :loading="saving" @click="saveList">{{ dirty ? '保存' : needsSync ? '重新分发' : '保存' }}</UiButton>
      </div>
    </div>

    <UiAlert v-if="loadError" type="error" variant="tonal" class="mb-5" closable @click:close="loadError = ''">{{ loadError }}</UiAlert>
    <UiAlert v-if="saveError" type="error" variant="tonal" class="mb-5" closable @click:close="saveError = ''">{{ saveError }}</UiAlert>
    <UiAlert v-if="toggleNotice" type="success" variant="tonal" density="compact" class="mb-5" closable @click:close="toggleNotice = ''">{{ toggleNotice }}</UiAlert>
    <UiAlert v-if="saveResults" :type="saveResultsAllOk ? 'success' : 'warning'" variant="tonal" class="mb-5" closable @click:close="saveResults = null">
      <div class="font-medium mb-1">{{ saveResultsAllOk ? '列表已保存，各智能体配置已更新' : '列表已保存，但以下智能体配置文件未更新' }}</div>
      <div v-for="result in saveResults" :key="result.key" class="flex flex-wrap items-center gap-1 text-sm">
        {{ result.name }}：{{ result.ok ? '已写入' : `${result.committed ? '已写入但收尾失败' : '未更新'}（${result.error || '后端未返回错误原因'}）` }}
        <UiTooltip v-if="result.path" :text="`复制 ${result.name} 配置路径`" location="top" theme="dark"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-folder-marker-outline" variant="text" size="x-small" :aria-label="`复制 ${result.name} 配置路径`" @click="copyText(result.path, '配置路径已复制')" /></template></UiTooltip>
      </div>
    </UiAlert>

    <DisclosureSection v-if="agentStatuses.length" title="客户端配置位置" description="查看读取状态，点击路径图标复制配置位置；修改后客户端可能需要重新加载配置。" icon="mdi-folder-open" class="mb-5">
      <div class="agent-grid">
        <div v-for="status in agentStatuses" :key="status.key">
          <div class="flex items-center flex-wrap gap-2">
            <span class="font-medium">{{ status.name }}</span>
            <UiBadge size="x-small" label :color="status.error ? 'error' : status.exists ? 'success' : undefined">{{ agentStatusLabel(status) }}</UiBadge>
            <UiTooltip :text="status.path ? `复制 ${status.name} 配置路径` : '未解析到配置路径'" location="top" theme="dark"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-folder-marker-outline" variant="text" size="x-small" :disabled="!status.path" :aria-label="`复制 ${status.name} 配置路径`" @click="copyText(status.path, '配置路径已复制')" /></template></UiTooltip>
          </div>
          <div v-if="status.error" class="text-xs text-destructive mt-1">{{ status.error }}</div>
        </div>
      </div>
    </DisclosureSection>

    <div class="list-toolbar mb-4">
      <UiInput v-model="search" class="mcp-search" label="搜索名称、命令或地址" prepend-inner-icon="mdi-magnify" clearable hide-details density="compact" />
      <span class="text-sm text-muted-foreground" aria-live="polite">{{ servers.length }} 个已管理 · {{ discoveredRows.length }} 个从应用发现</span>
      <span class="flex-1" ></span>
      <span class="text-xs text-muted-foreground">开关自动保存 · 内容编辑后保存</span>
    </div>

    <UiProgress v-if="loading" indeterminate color="primary" class="mb-4" />

    <UiCard elevation="0" class="mcp-list-card">
      <UiTable density="comfortable">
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
          <tr v-if="!loading && filteredManaged.length === 0 && filteredDiscovered.length === 0">
            <td :colspan="AGENT_OPTIONS.length + 2" class="text-center text-muted-foreground py-10">{{ !loaded ? '列表未加载，请刷新重试' : search ? '没有匹配的 MCP' : '未发现 MCP，可点击“新增 MCP”添加' }}</td>
          </tr>
          <tr v-for="{ server, index } in filteredManaged" :key="`managed:${index}`">
            <td class="server-cell">
              <div class="flex items-center flex-wrap gap-2 mb-1">
                <span class="font-bold">{{ server.name }}</span>
                <UiBadge size="x-small" variant="outlined">{{ server.transport }}</UiBadge>
                <UiBadge v-if="!server.agents.length" size="x-small" variant="outlined">未启用</UiBadge>
                <UiBadge v-if="hasDrift(server)" size="x-small" color="warning" variant="tonal">应用配置有差异</UiBadge>
              </div>
              <code class="mcp-target" :title="targetText(server)">{{ targetText(server) }}</code>
              <div v-if="server.agentConfigs" class="text-xs text-muted-foreground mt-1" :title="variantDetails(server)">按应用保留启动方式（悬停查看）</div>
            </td>
            <td v-for="agent in AGENT_OPTIONS" :key="agent.key" class="text-center">
              <UiButton
                v-bind="toggleButtonProps(server, agent)"
                variant="text"
                @click="setAgentEnabled(index, agent.key, !actualEnabled(server, agent.key))"
              />
            </td>
            <td class="text-right whitespace-nowrap">
              <UiTooltip text="编辑" location="top" theme="dark"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-pencil" variant="text" size="small" :aria-label="`编辑 ${server.name}`" :disabled="!editable" @click="openEdit(index)" /></template></UiTooltip>
              <UiTooltip text="删除" location="top" theme="dark"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-delete" color="error" variant="text" size="small" :aria-label="`删除 ${server.name}`" :disabled="!editable" @click="confirmDelete(index)" /></template></UiTooltip>
            </td>
          </tr>
          <tr v-for="row in filteredDiscovered" :key="row.key" class="discovered-row">
            <td class="server-cell">
              <div class="flex items-center flex-wrap gap-2 mb-1">
                <span class="font-bold">{{ row.name }}</span>
                <UiBadge v-if="row.server" size="x-small" variant="outlined">{{ row.server.transport }}</UiBadge>
                <UiBadge size="x-small" color="info" variant="tonal">从应用发现</UiBadge>
                <UiBadge v-if="row.conflict" size="x-small" color="warning" variant="tonal">同名配置不同</UiBadge>
              </div>
              <code v-if="row.server" class="mcp-target" :title="targetText(row.server)">{{ targetText(row.server) }}</code>
              <div class="text-xs text-muted-foreground mt-1">来源：{{ sourceLabels(row.sources) }}</div>
              <div v-if="row.server && row.sources.length > 1" class="text-xs text-muted-foreground mt-1" :title="variantDetails(row.server)">按应用保留启动方式（悬停查看）</div>
              <div v-if="row.error" class="text-xs text-destructive mt-1">{{ row.error }}</div>
              <div v-if="row.warning" class="text-xs text-warning mt-1">{{ row.warning }}</div>
            </td>
            <td v-for="agent in AGENT_OPTIONS" :key="agent.key" class="text-center">
              <UiButton
                v-if="row.server"
                v-bind="toggleButtonProps(row.server, agent, row.name)"
                variant="text"
                @click="toggleServer(row.server, agent.key, !actualEnabled(row.server, agent.key))"
              />
              <span v-else class="text-xs text-muted-foreground">{{ row.sources.includes(agent.key) ? '无法识别' : '—' }}</span>
            </td>
            <td class="text-right whitespace-nowrap">
              <UiTooltip text="编辑" location="top" theme="dark"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-pencil" variant="text" size="small" :aria-label="`编辑 ${row.name}`" :disabled="!editable || !row.server" @click="openDetectedEdit(row)" /></template></UiTooltip>
              <UiTooltip text="删除" location="top" theme="dark"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-delete" color="error" variant="text" size="small" :aria-label="`删除 ${row.name}`" :disabled="!editable || !row.server" @click="confirmDetectedDelete(row)" /></template></UiTooltip>
            </td>
          </tr>
        </tbody>
      </UiTable>
    </UiCard>

    <AppDialog v-model="dialogOpen" :title="editingIndex === null && !editingSource ? '新增 MCP' : '编辑 MCP'" description="支持粘贴启动命令自动识别，或分项填写连接信息。" size="lg">
      <UiAlert v-if="formError" type="error" variant="tonal" density="compact" class="mb-4">{{ formError }}</UiAlert>
      <UiAlert v-if="importHint" type="info" variant="tonal" density="compact" class="mb-4">{{ importHint }}</UiAlert>
      <UiToggleGroup :model-value="inputMode" mandatory divided color="primary" density="comfortable" class="mb-4" @update:model-value="setInputMode">
        <UiButton value="command">粘贴命令</UiButton>
        <UiButton value="fields">分项填写</UiButton>
      </UiToggleGroup>
      <div class="grid grid-cols-12 gap-4">
        <div class="min-w-0 col-span-12 md:col-span-6"  ><UiInput v-model="form.name" label="名称" hint="仅允许字母、数字、下划线和连字符，1–64 个字符" persistent-hint /></div>
        <div class="min-w-0 col-span-12 md:col-span-6"  ><UiSelect :model-value="form.transport" :items="TRANSPORT_OPTIONS" label="传输方式" @update:model-value="onTransportChange" /></div>
      </div>
      <template v-if="inputMode === 'command' && form.transport === 'stdio'">
        <UiTextarea :model-value="commandText" label="MCP 启动命令" placeholder="npx -y @playwright/mcp@latest --extension" hint="粘贴完整命令，自动识别命令、参数和名称；支持带引号的路径与参数。" persistent-hint rows="3" :error-messages="commandParseError" @update:model-value="applyCommandText" />
        <div v-if="form.command && !commandParseError" class="command-preview mt-3 mb-4 text-sm">
          <div>命令：<code>{{ form.command }}</code></div>
          <JsonPreviewTrigger :data="form.argsText" title="MCP 参数">参数：<code>{{ form.argsText }}</code></JsonPreviewTrigger>
          <JsonPreviewTrigger v-if="form.envText !== '{}'" :data="form.envText" title="MCP 环境变量">环境变量：<code>{{ form.envText }}</code></JsonPreviewTrigger>
        </div>
      </template>
      <template v-else-if="form.transport === 'stdio'">
        <UiInput v-model="form.command" label="命令" placeholder="例如 npx" />
        <JsonPreviewTrigger :data="form.argsText" title="MCP 参数"><UiTextarea v-model="form.argsText" label="参数" hint="支持 JSON 字符串数组，或每行一个参数（忽略空行）" persistent-hint rows="3" no-resize /></JsonPreviewTrigger>
        <JsonPreviewTrigger :data="form.envText" title="MCP 环境变量"><UiTextarea v-model="form.envText" label="环境变量" hint="支持 JSON 对象，或每行一个 KEY=VALUE" persistent-hint rows="3" no-resize /></JsonPreviewTrigger>
      </template>
      <template v-else>
        <UiInput v-model="form.url" label="URL" placeholder="https://example.com/mcp" />
        <JsonPreviewTrigger :data="form.headersText" title="MCP 请求头"><UiTextarea v-model="form.headersText" label="请求头" hint="支持 JSON 对象，或每行一个 KEY=VALUE" persistent-hint rows="3" no-resize /></JsonPreviewTrigger>
      </template>
      <div class="text-sm font-medium mt-2 mb-1">分发到</div>
      <div class="flex flex-wrap gap-4">
        <UiCheckbox v-for="agent in AGENT_OPTIONS" :key="agent.key" v-model="form.agents" :value="agent.key" :label="agent.label" density="compact" hide-details />
      </div>
      <template #actions>
        <UiButton variant="text" @click="dialogOpen = false">取消</UiButton>
        <UiButton color="primary" @click="submitForm">应用到列表</UiButton>
      </template>
    </AppDialog>

    <ConfirmDialog
      v-model="deleteDialog"
      title="删除 MCP"
      :message="`将删除「${deletingServer?.name || ''}」${deletingSource ? `（来源：${sourceLabels(deletingSource.sources)}）` : ''}。点击页面「保存」后，会从对应应用中移除配置并清理停用记录。`"
      confirm-text="删除"
      @confirm="deleteServer"
    />
    <ConfirmDialog
      :model-value="pendingConfirm !== null"
      :message="pendingConfirm?.message ?? ''"
      :title="pendingConfirm?.title"
      :confirm-text="pendingConfirm?.confirmText"
      :cancel-text="pendingConfirm?.cancelText"
      :confirm-color="pendingConfirm?.confirmColor"
      @update:model-value="cancelConfirm"
      @confirm="acceptConfirm"
    />
  </div>
</template>

<script setup lang="ts">
defineProps<{ embedded?: boolean }>()
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import DisclosureSection from '@/shared/components/layout/DisclosureSection.vue'
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useClipboard } from '@/shared/composables/useClipboard'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { mcpApi } from '@/api/mcp'

import { useAuthStore } from '@/shared/stores/auth'
import { AGENT_OPTIONS, emptyForm, parseKeyValueLines, parseArgs, validateHttpUrl, toPayload, connectionOf, configForAgent, configKey, formFromServer, type McpFormState } from '@/features/extensions/mcp/utils/mcpForm'
import { discoverRows, sourceKey, withDetectedConfigs, type DiscoveredRow } from '@/features/extensions/mcp/utils/mcpDiscovery'
import { formatMcpCommand, parseMcpCommand } from '@/features/extensions/mcp/utils/mcpCommand'
import type { AgentResult, AgentStatus, DetectedMcpServer, McpAdoption, McpAgentKey, McpServer, McpTransport } from '@/types'

// 智能体顺序与展示名固定。保存时 agents 按此顺序输出，使草稿与服务端快照可直接比较。
const { pending: pendingConfirm, askConfirm, acceptConfirm, cancelConfirm } = useConfirm()
const { copyText } = useClipboard()
const auth = useAuthStore()
let active: AbortController | undefined
function beginRequest() {
  active?.abort()
  active = new AbortController()
  return active
}
const TRANSPORT_OPTIONS: { title: string; value: McpTransport }[] = [
  { title: 'stdio（本地命令）', value: 'stdio' },
  { title: 'http（远程地址）', value: 'http' }
]
// 与后端契约一致：名称只允许 ASCII 字母、数字、下划线与连字符。
const NAME_PATTERN = /^[A-Za-z0-9_-]{1,64}$/

const loading = ref(false)
const saving = ref(false)
// 只有成功读取到 revision 后才允许编辑与保存；没有可信版本号时提交会绕过冲突检测。
const loaded = ref(false)
const loadError = ref('')
const saveError = ref('')
const revision = ref('')
// 最近一次服务端确认的列表（规范化后），用于判断草稿是否有未保存修改。
const baseline = ref<McpServer[]>([])
// 草稿列表：增删改只作用于此，点击保存后才通过 PUT 整份提交。
const servers = ref<McpServer[]>([])
const agentStatuses = ref<AgentStatus[]>([])
const saveResults = ref<AgentResult[] | null>(null)
const dialogOpen = ref(false)
const editingIndex = ref<number | null>(null)
const formError = ref('')
const form = reactive<McpFormState>(emptyForm())
const inputMode = ref<'command' | 'fields'>('command')
const commandText = ref('')
const { dirty: formDirty, markSaved: markFormLoaded } = useDraftSnapshot(() => [form, commandText.value])
watch(dialogOpen, open => { if (open) markFormLoaded() }, { flush: 'sync' })
const commandParseError = ref('')
const suggestedCommandName = ref('')
const deleteDialog = ref(false)
const deletingIndex = ref<number | null>(null)
const search = ref<string | null>('')
const detected = ref<DetectedMcpServer[]>([])
const editingSource = ref<DiscoveredRow | null>(null)
const deletingSource = ref<DiscoveredRow | null>(null)
const pendingChanges = ref<McpAdoption[]>([])
const importHint = ref('')
const toggling = ref('')
const toggleNotice = ref('')

const editable = computed(() => loaded.value && !saving.value && !loading.value)
const hasDraftChanges = computed(() => pendingChanges.value.length > 0 || JSON.stringify(servers.value.map(toPayload)) !== JSON.stringify(baseline.value.map(toPayload)))
const dirty = hasDraftChanges
const saveResultsAllOk = computed(() => saveResults.value?.every(result => result.ok) ?? false)
const deletingServer = computed(() => deletingSource.value?.server ?? (deletingIndex.value === null ? null : servers.value[deletingIndex.value] ?? null))

const variantDetails = (server: McpServer): string => AGENT_OPTIONS
  .filter(agent => server.agentConfigs?.[agent.key])
  .map(agent => `${agent.label}：${targetText(configForAgent(server, agent.key))}`).join('\n')

const discoveredRows = computed(() => discoverRows(detected.value, baseline.value, servers.value, pendingChanges.value))

const matchesSearch = (name: string, server?: McpServer) => {
  const query = (search.value ?? '').trim().toLocaleLowerCase()
  return !query || `${name} ${server ? `${targetText(server)} ${variantDetails(server)}` : ''}`.toLocaleLowerCase().includes(query)
}
// 保留原数组下标；搜索后编辑或勾选不能误操作其它行。
const filteredManaged = computed(() => servers.value.map((server, index) => ({ server, index }))
  .filter(({ server }) => matchesSearch(server.name, server)))
const filteredDiscovered = computed(() => discoveredRows.value.filter(row => matchesSearch(row.name, row.server)))
const sourceLabels = (sources: McpAgentKey[]) => AGENT_OPTIONS.filter(agent => sources.includes(agent.key)).map(agent => agent.label).join('、')
const draftCount = (agent: McpAgentKey) => servers.value.filter(server => server.agents.includes(agent)).length
const activeLabel = (agent: McpAgentKey) => {
  const status = agentStatuses.value.find(item => item.key === agent)
  if (!status || status.error) return '状态未知'
  return `${status.active} 个启用`
}
const detectedSources = computed(() => {
  const bySource = new Map<string, DetectedMcpServer>()
  const enabledConfigs = new Set<string>()
  for (const entry of detected.value) {
    const key = sourceKey(entry.agent, entry.name)
    if (!bySource.has(key)) bySource.set(key, entry)
    if (entry.enabled && entry.server) enabledConfigs.add(sourceKey(entry.agent, configKey(entry.server)))
  }
  return { bySource, enabledConfigs }
})
const actualEnabled = (server: McpServer, agent: McpAgentKey) =>
  detectedSources.value.enabledConfigs.has(sourceKey(agent, configKey(configForAgent(server, agent))))
const toggleKey = (server: McpServer, agent: McpAgentKey) => `${agent}:${configKey(server)}`
const toggleBlockReason = (server: McpServer, agent: McpAgentKey) => {
  const status = agentStatuses.value.find(item => item.key === agent)
  if (!status || status.error || !status.path) return status?.error || '应用配置状态未知，请刷新'
  const entry = detectedSources.value.bySource.get(sourceKey(agent, server.name))
  if (entry && (!entry.server || configKey(entry.server) !== configKey(configForAgent(server, agent)))) return '该应用中存在不同的同名配置，请更名后再启用'
  return ''
}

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
const refreshAfterToggle = async (request: AbortController, hadDrafts: boolean, previousNames: Set<string>, ok: boolean) => {
  try {
    const state = await mcpApi.getMcp(request.signal)
    if (request.signal.aborted) return
    revision.value = state.revision
    baseline.value = withDetectedConfigs(state.servers, state.detected)
    if (!hadDrafts) servers.value = baseline.value.map(toPayload)
    else {
      // 首次从发现行操作开关会登记托管条目，不能把它误判为用户删除的草稿。
      for (const item of baseline.value) {
        if (!previousNames.has(item.name) && !servers.value.some(draft => draft.name === item.name)) servers.value.push(toPayload(item))
      }
    }
    agentStatuses.value = state.agents
    detected.value = state.detected
    // 本页开关改变了文件版本；只有原始条目仍一致时才推进草稿的来源版本。
    for (const change of pendingChanges.value) {
      const entry = detectedSources.value.bySource.get(sourceKey(change.agent, change.server.name))
      const status = state.agents.find(item => item.key === change.agent)
      if (entry?.server && status && !status.error && configKey(entry.server) === configKey(change.server)) change.agentRevision = status.revision
    }
    if (!ok) loaded.value = false
  } catch (error) {
    if (request.signal.aborted) return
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
  const hadDrafts = hasDraftChanges.value
  const previousNames = new Set(baseline.value.map(item => item.name))
  saving.value = true
  const request = beginRequest()
  toggling.value = toggleKey(server, agent)
  saveError.value = ''
  toggleNotice.value = ''
  try {
    const target = configForAgent(server, agent)
    const result = await mcpApi.toggleMcp({ revision: revision.value, agentRevision: status.revision, agent, server: toPayload(target), enabled }, request.signal)
    if (request.signal.aborted) return
    revision.value = result.revision
    const outcome = result.agents.find(item => item.key === agent)
    if (!outcome?.ok) saveError.value = `${outcome?.committed ? '目标配置已写入，但收尾失败：' : ''}${outcome?.error || '后端未确认应用配置写入结果'}；请刷新核对后再操作。`
    else toggleNotice.value = `${server.name} 已在 ${status.name} 中${enabled ? '启用' : '禁用'}`
    if (outcome?.ok) applyToggleToDrafts(target, agent, enabled)
    await refreshAfterToggle(request, hadDrafts, previousNames, !!outcome?.ok)
  } catch (error) {
    if (request.signal.aborted) return
    loaded.value = false
    saveError.value = `${apiErrorText(error)}；请刷新核对后再操作，不要直接重复提交。`
  } finally {
    if (active === request) { toggling.value = ''; saving.value = false }
  }
}
const driftByName = computed(() => {
  const drift = new Map<string, boolean>()
  for (const server of baseline.value) {
    if (drift.has(server.name)) continue
    const changed = server.agents.some(agent => {
      if (agentStatuses.value.find(status => status.key === agent)?.error) return true
      const entry = detectedSources.value.bySource.get(sourceKey(agent, server.name))
      return !entry?.server || !entry.enabled || configKey(entry.server) !== configKey(configForAgent(server, agent))
    })
    drift.set(server.name, changed)
  }
  return drift
})
const hasDrift = (server: McpServer) => driftByName.value.get(server.name) ?? false
const needsSync = computed(() => (saveResults.value?.some(result => !result.ok) ?? false) || baseline.value.some(hasDrift))

// 只记录用户操作过的来源及原始版本，保存时才能接管这些具体条目。
const stageChanges = (server: McpServer, replacement: string, sources?: McpAgentKey[]) => {
  const changes = pendingChanges.value.map(change => ({ ...change }))
  for (const change of changes) {
    if (change.replacement === server.name) change.replacement = replacement
  }
  for (const entry of detected.value) {
    if (!entry.server || (sources && !sources.includes(entry.agent))
      || configKey(entry.server) !== configKey(configForAgent(server, entry.agent))) continue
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

const openDetectedEdit = (row: DiscoveredRow) => {
  if (!editable.value || !row.server) return
  editingIndex.value = null
  editingSource.value = row
  Object.assign(form, formFromServer(row.server))
  inputMode.value = 'fields'
  formError.value = ''
  importHint.value = `来源：${sourceLabels(row.sources)}。修改后点击页面“保存”更新应用配置。`
  if (servers.value.some(server => server.name === row.name)) {
    form.name = `${row.name.slice(0, 42)}-${row.sources[0]}`
    importHint.value += '统一列表中已有不同的同名配置，已建议新名称。'
  }
  dialogOpen.value = true
}

const confirmDetectedDelete = (row: DiscoveredRow) => {
  if (!editable.value || !row.server) return
  deletingIndex.value = null
  deletingSource.value = row
  deleteDialog.value = true
}

const applyCommandText = (text: string) => {
  commandText.value = text
  commandParseError.value = ''
  try {
    const parsed = parseMcpCommand(text)
    form.transport = 'stdio'
    form.command = parsed.command ?? ''
    form.argsText = JSON.stringify(parsed.args ?? [])
    form.envText = JSON.stringify(parsed.env ?? {})
    if (!form.name || form.name === suggestedCommandName.value) form.name = parsed.suggestedName
    suggestedCommandName.value = parsed.suggestedName
  } catch (error) {
    commandParseError.value = error instanceof Error ? error.message : '命令识别失败'
  }
}

const setInputMode = (mode: 'command' | 'fields') => {
  if (mode === inputMode.value) return
  if (mode === 'command') {
    // 用 JSON 引号回填，保证从分项模式切回来时不丢失空参数和路径。
    try {
      const text = formatMcpCommand(form.command, parseArgs(form.argsText))
      const env = parseKeyValueLines(form.envText, '环境变量')
      commandText.value = Object.entries(env).map(([key, value]) => `${key}=${formatMcpCommand(value)}`).concat(text).join(' ')
      form.transport = 'stdio'
      form.url = ''
      form.headersText = ''
      commandParseError.value = ''
    } catch (error) {
      formError.value = error instanceof Error ? error.message : '请先修正分项配置'
      return
    }
  }
  inputMode.value = mode
}

const buildServerFromForm = (): McpServer => {
  const name = form.name.trim()
  if (!NAME_PATTERN.test(name)) throw new Error('名称只能包含字母、数字、下划线和连字符，长度为 1–64 个字符')
  if (servers.value.some((server, index) => server.name === name && index !== editingIndex.value)) {
    throw new Error(`名称 ${name} 已存在`)
  }
  const agents = [...form.agents]
  if (agents.includes('dsh') && name.length > 32) throw new Error('DSH 的 MCP 名称最长为 32 个字符')
  if (form.transport === 'stdio') {
    const command = form.command.trim()
    if (!command) throw new Error('stdio 传输必须填写命令')
    return toPayload({
      name,
      transport: 'stdio',
      command,
      args: parseArgs(form.argsText),
      env: parseKeyValueLines(form.envText, '环境变量'),
      agents
    })
  }
  const url = form.url.trim()
  if (!url) throw new Error('http 传输必须填写 URL')
  validateHttpUrl(url)
  return toPayload({
    name,
    transport: 'http',
    url,
    headers: parseKeyValueLines(form.headersText, '请求头'),
    agents
  })
}

const targetText = (server: McpServer) => server.transport === 'stdio'
  ? [server.command ?? '', ...(server.args ?? [])].join(' ').trim()
  : (server.url ?? '')

const agentStatusLabel = (status: AgentStatus) => {
  if (status.error) return '读取失败'
  if (!status.path) return '路径未知'
  return status.exists ? `${status.count} 个 MCP · ${status.active} 个启用` : '文件不存在'
}

const loadList = async () => {
  if (loading.value || saving.value) return
  const request = beginRequest()
  loading.value = true
  loaded.value = false
  loadError.value = ''
  try {
    const data = await mcpApi.getMcp(request.signal)
    if (request.signal.aborted) return
    const normalized = withDetectedConfigs(data.servers, data.detected)
    revision.value = data.revision
    baseline.value = normalized
    servers.value = normalized.map(toPayload)
    agentStatuses.value = data.agents
    detected.value = data.detected
    pendingChanges.value = []
    saveResults.value = null
    loaded.value = true
  } catch (error) {
    if (request.signal.aborted) return
    loaded.value = false
    loadError.value = apiErrorText(error)
  } finally {
    if (active === request) loading.value = false
  }
}

const reloadList = async () => {
  if (saving.value || loading.value || dialogOpen.value) return
  if (!hasDraftChanges.value) {
    await loadList()
    return
  }
  askConfirm({
    message: '刷新会丢弃未保存的修改，是否继续？',
    confirmText: '继续刷新',
    action: () => loadList()
  })
}

const saveList = async () => {
  if (!editable.value || (!dirty.value && !needsSync.value)) return
  saving.value = true
  const request = beginRequest()
  saveError.value = ''
  saveResults.value = null
  try {
    const payload = servers.value.map(toPayload)
    const result = await mcpApi.saveMcp(revision.value, payload, pendingChanges.value, request.signal)
    if (request.signal.aborted) return
    revision.value = result.revision
    baseline.value = payload
    saveResults.value = result.agents
    // 部分应用写入失败时保留原始编辑信息，防止删除操作失去重试范围。
    pendingChanges.value = pendingChanges.value.filter(change => !result.agents.find(agent => agent.key === change.agent)?.ok)
    // 仅重新读取状态，不能把读取失败误报为保存失败，也不能触发再次写入。
    try {
      const state = await mcpApi.getMcp(request.signal)
      if (request.signal.aborted) return
      agentStatuses.value = state.agents
      detected.value = state.detected
      if (result.agents.some(agent => !agent.ok)) loaded.value = false
    } catch (error) {
      if (request.signal.aborted) return
      loaded.value = false
      loadError.value = `列表已保存，但未能读取应用最新状态：${apiErrorText(error)}。请刷新查看。`
    }
  } catch (error) {
    if (request.signal.aborted) return
    loaded.value = false
    // 冲突时保留用户草稿，交由用户选择刷新或更名，不自动丢弃编辑内容。
    saveError.value = error instanceof ApiError && error.code === 'revision_conflict'
      ? '列表已被外部修改，当前草稿已保留。请记录修改后刷新，再重新应用。'
      : `${apiErrorText(error)}；当前草稿已保留，请刷新核对，不要直接重复提交。`
  } finally {
    if (active === request) saving.value = false
  }
}

const setAgentEnabled = (index: number, key: McpAgentKey, enabled: boolean) => toggleServer(servers.value[index], key, enabled)

const openCreate = () => {
  importHint.value = ''
  editingSource.value = null
  editingIndex.value = null
  Object.assign(form, emptyForm())
  inputMode.value = 'command'
  commandText.value = ''
  commandParseError.value = ''
  suggestedCommandName.value = ''
  formError.value = ''
  dialogOpen.value = true
}

const openEdit = (index: number) => {
  editingSource.value = null
  importHint.value = servers.value[index].agentConfigs
    ? '已保留各应用原有启动方式。修改命令、参数或连接信息后，将按新配置统一分发。'
    : ''
  editingIndex.value = index
  Object.assign(form, formFromServer(servers.value[index]))
  inputMode.value = 'fields'
  formError.value = ''
  dialogOpen.value = true
}

// 切换传输方式时清空另一种传输的字段，避免残留的 command 或 url 被误提交。
const onTransportChange = (value: McpTransport) => {
  if (value === form.transport) return
  form.transport = value
  if (value === 'http') inputMode.value = 'fields'
  if (value === 'stdio') {
    form.url = ''
    form.headersText = ''
  } else {
    form.command = ''
    form.argsText = ''
    form.envText = ''
  }
}

const submitForm = () => {
  try {
    if (inputMode.value === 'command') {
      applyCommandText(commandText.value)
      if (commandParseError.value) throw new Error(commandParseError.value)
    }
    const server = buildServerFromForm()
    const previous = editingIndex.value === null ? editingSource.value?.server : servers.value[editingIndex.value]
    if (previous && configKey({ ...server, name: previous.name }) === configKey(previous)) {
      server.agentConfigs = toPayload(previous).agentConfigs
    }
    // 已管理条目没有变化时不接管新来源，避免仅确认表单就产生待保存操作。
    if (editingIndex.value !== null && previous
      && JSON.stringify(toPayload(server)) === JSON.stringify(toPayload(previous))) {
      dialogOpen.value = false
      return
    }
    if (previous) stageChanges(previous, server.name, editingSource.value?.sources)
    if (editingIndex.value === null) servers.value.push(server)
    else servers.value[editingIndex.value] = server
    dialogOpen.value = false
  } catch (error) {
    formError.value = error instanceof Error ? error.message : '表单校验失败'
  }
}

const confirmDelete = (index: number) => {
  deletingSource.value = null
  deletingIndex.value = index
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
onUnmounted(() => active?.abort())
watch(() => auth.generation, () => {
  active?.abort(); active = undefined
  loaded.value = false; loading.value = false; saving.value = false; toggling.value = ''
  revision.value = ''; baseline.value = []; servers.value = []; agentStatuses.value = []; detected.value = []
  pendingChanges.value = []; saveResults.value = null; loadError.value = ''; saveError.value = ''; toggleNotice.value = ''
  dialogOpen.value = false; deleteDialog.value = false; editingSource.value = null; deletingSource.value = null
  Object.assign(form, emptyForm()); commandText.value = ''; importHint.value = ''; formError.value = ''; commandParseError.value = ''
  cancelConfirm()
})
</script>

<style scoped>
@reference "@/styles/index.css";

.mcp-page { @apply w-full; }
.mcp-header-sticky {
  @apply relative min-w-0;
}
.list-toolbar { @apply flex items-center flex-wrap gap-3 rounded-card border border-border bg-card p-4; }
.mcp-search { @apply [flex:0_1_400px] min-w-55; }
.agent-grid { @apply grid gap-x-4 gap-y-2 [grid-template-columns:repeat(auto-fit,_minmax(min(100%,_220px),_1fr))]; }
.mcp-list-card { @apply rounded-card overflow-hidden; }
.server-column { @apply w-full; }
.agent-column { @apply min-w-27 whitespace-nowrap; }
.server-cell { @apply pt-4! pb-4!; }
.mcp-target { @apply block [max-width:min(660px,_48vw)] overflow-hidden text-ellipsis whitespace-nowrap [font-size:13px] [line-height:1.6]; }
.command-preview { @apply p-3 rounded-badge [background:color-mix(in_srgb,_var(--foreground)_4%,_transparent)] [overflow-wrap:anywhere]; }
@media (max-width: 600px) {
  .mcp-search { @apply [flex-basis:100%]; }
  .agent-column { @apply min-w-22.5; }
  .mcp-target { @apply max-w-65; }
}
</style>
