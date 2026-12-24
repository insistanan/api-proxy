<template>
  <div class="min-w-0 space-y-4">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h2 class="text-lg font-semibold">智能体编排</h2>
        <p class="mt-1 text-sm text-muted-foreground">实时查看并发编排任务，或组合工作区、智能体与任务卡片设计流程。</p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <UiTabs v-model="activeTab" class="w-fit" aria-label="智能体编排视图">
          <UiButton role="tab" value="monitor" variant="text" prepend-icon="mdi-play-circle">
            运行监控 ({{ runs.length }})
          </UiButton>
          <UiButton role="tab" value="designer" variant="text" prepend-icon="mdi-source-branch">
            画布编排 ({{ flows.length }})
          </UiButton>
        </UiTabs>
        <UiButton
          size="small"
          variant="outlined"
          prepend-icon="mdi-refresh"
          :disabled="locked"
          @click="handleRefreshAgents"
        >
          检测本机智能体
        </UiButton>
      </div>
    </div>

    <div
      class="flex flex-wrap items-center gap-2 rounded-card border border-border bg-(--surface) px-3.5 py-2.5 text-xs"
    >
      <span class="font-medium text-muted-foreground">本机已检测客户端：</span>
      <span v-if="loadingEditor" class="text-muted-foreground">正在检测…</span>
      <template v-else>
        <UiBadge
          v-for="agent in agents"
          :key="agent.id"
          :color="agent.managed ? 'success' : 'secondary'"
          :title="agent.skillError || agent.versionError || agent.configError"
          :prepend-icon="agent.managed ? 'mdi-check-circle' : 'mdi-close-circle'"
          size="x-small"
        >
          {{ agent.displayName }}{{ agent.version ? ` v${agent.version}` : '' }} · {{ agentAvailability(agent) }}
        </UiBadge>
        <RouterLink class="text-primary underline" to="/skills">管理编排 Skill</RouterLink>
        <details v-if="agents.some(item => item.skillError || item.configError || item.versionError)" class="w-full">
          <summary class="cursor-pointer py-1">检测详情</summary>
          <div v-for="agent in agents" :key="agent.id" class="leading-6 wrap-anywhere">
            <p v-if="agent.skillError || agent.versionError || agent.configError">
              {{ agent.displayName }}：{{
                [agent.versionError, agent.skillError, agent.configError].filter(Boolean).join('；')
              }}
            </p>
          </div>
        </details>
      </template>
      <RelayPolicy v-if="auth.isAuthenticated" :key="auth.generation" />
    </div>

    <UiAlert v-if="editorError" type="error">
      {{ editorError }}
      <UiButton variant="text" size="small" :disabled="locked" @click="loadAll()">重新读取画布列表</UiButton>
    </UiAlert>
    <UiAlert v-if="conflict && !reloadRequired" type="warning">
      已保存的编排与草稿不同。可将草稿另存为新编排，或加载已保存的版本。
      <UiButton variant="text" size="small" :disabled="locked" @click="importDraft(draft())">转为新草稿</UiButton>
      <UiButton variant="text" size="small" :disabled="locked" @click="handleSelectFlow(conflict.id)"
        >加载已保存版本</UiButton
      >
    </UiAlert>
    <UiAlert v-if="runsError" type="error">{{ runsError }}</UiAlert>
    <UiAlert v-if="streamError" type="warning">{{ streamError }}</UiAlert>

    <section v-show="activeTab === 'monitor'" class="grid min-w-0 gap-4 xl:grid-cols-[18rem_minmax(0,1fr)_22rem]">
      <aside
        class="flex max-h-64 min-w-0 flex-col rounded-card border border-border bg-(--surface) xl:max-h-[75vh] xl:min-h-[26rem]"
      >
        <header class="flex items-center justify-between gap-2 border-b border-border px-3.5 py-3">
          <div class="flex items-center gap-1.5">
            <h3 class="text-sm font-semibold">并发运行列表</h3>
            <span class="text-xs text-muted-foreground">{{ runs.length }}</span>
          </div>
          <UiBadge :color="catalogStreaming ? 'primary' : 'secondary'" size="x-small">
            {{ catalogStreaming ? '实时同步' : '未连接' }}
          </UiBadge>
        </header>

        <div v-if="loadingRuns" class="p-4 text-center text-sm text-muted-foreground">正在连接实时运行流…</div>
        <div v-else-if="!runs.length" class="flex flex-1 flex-col items-center justify-center p-5 text-center">
          <UiIcon icon="mdi-robot-outline" :size="30" class="mb-2 text-muted-foreground/60" />
          <p class="text-sm font-medium text-foreground">暂无正在运行的编排任务</p>
          <p class="mt-1 text-xs leading-5 text-muted-foreground">
            为「通用」或对应客户端（OpenCode / Codex / Claude Code / Pi）启用「智能体编排」后，可从画布启动，或在
            OpenCode 对话中调用 @agent-orchestration。
          </p>
        </div>
        <ul v-else class="flex-1 divide-y divide-border/70 overflow-y-auto">
          <li v-for="item in runs" :key="item.id" class="group relative">
            <button
              type="button"
              :aria-pressed="selectedRunId === item.id"
              class="w-full cursor-pointer py-3 pl-3.5 pr-9 text-left transition-colors focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary"
              :class="selectedRunId === item.id ? 'bg-primary/10' : 'hover:bg-muted/40'"
              @click="selectedRunId = item.id"
            >
              <div class="flex items-start justify-between gap-2">
                <p class="min-w-0 flex-1 truncate text-sm font-medium text-foreground">{{ item.title }}</p>
                <UiBadge
                  :color="runStatusMeta(item.status).color"
                  :prepend-icon="runStatusMeta(item.status).icon"
                  size="x-small"
                >
                  {{ runStatusMeta(item.status).label }}
                </UiBadge>
              </div>
              <div class="mt-1.5 flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
                <span>{{ item.source === 'skill' ? '原生会话' : '画布启动' }}</span>
                <span v-if="item.taskCount" class="tabular-nums"
                  >{{ item.doneCount }} / {{ item.taskCount }} 已完成</span
                >
                <span v-else>只读归档</span>
                <span>{{ formatShortDateTime(item.updatedAt) }}</span>
              </div>
            </button>
            <button
              type="button"
              title="删除记录"
              aria-label="删除运行记录"
              class="absolute right-1.5 top-2.5 inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded-md text-muted-foreground opacity-60 transition-opacity hover:bg-destructive/10 hover:text-destructive group-hover:opacity-100 focus-visible:opacity-100"
              @click.stop="askDeleteRun(item.id, !item.completedAt || !item.taskCount)"
            >
              <UiIcon icon="mdi-delete" :size="15" />
            </button>
          </li>
        </ul>
      </aside>

      <div class="min-w-0 space-y-3">
        <template v-if="activeRun">
          <div
            class="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border bg-(--surface) px-4 py-3"
          >
            <div class="min-w-0 space-y-0.5">
              <div class="flex flex-wrap items-center gap-2">
                <h3 class="truncate text-base font-semibold text-foreground">{{ activeRun.title }}</h3>
                <UiBadge
                  :color="runStatusMeta(activeRun.status).color"
                  :prepend-icon="runStatusMeta(activeRun.status).icon"
                  size="x-small"
                >
                  {{ runStatusMeta(activeRun.status).label }}
                </UiBadge>
              </div>
              <p v-if="activeRun.execution" class="flex flex-wrap gap-x-3 text-xs text-muted-foreground">
                <span>{{ activeRun.source === 'skill' ? '原生会话' : '画布启动' }}</span>
                <span>{{ activeRun.execution.steps.length }} 个任务</span>
                <span>{{ formatShortDateTime(activeRun.createdAt) }} 开始</span>
              </p>
              <p v-else class="truncate font-mono text-xs text-muted-foreground">
                {{ activeRun.client }} · 思考等级 {{ activeRun.thinkingLevel || '客户端默认'
                }}<span v-if="activeRun.sessionId"> · Session {{ activeRun.sessionId }}</span>
              </p>
            </div>
            <UiButton
              size="small"
              variant="text"
              color="error"
              prepend-icon="mdi-delete"
              @click="askDeleteRun(activeRun.id, !activeRun.execution || !activeRun.completedAt)"
            >
              删除记录
            </UiButton>
          </div>

          <ExecutionPanel
            v-if="activeRun.execution"
            :key="activeRun.id"
            :run="activeRun"
            :plan="activeRun.execution"
            :live="runStreaming && activeTab === 'monitor'"
            :agents="agents"
            :reload="reloadRun"
          />
          <section
            v-else
            :key="`archive-${activeRun.id}`"
            class="space-y-3 rounded-card border border-border bg-(--surface) p-4 text-sm wrap-anywhere"
          >
            <h4 class="font-semibold">只读归档</h4>
            <p v-if="activeRun.prompt" class="whitespace-pre-wrap">{{ activeRun.prompt }}</p>
            <template v-for="node in activeRun.graph?.nodes" :key="node.id">
              <details v-if="node.kind === 'task'" class="space-y-2">
                <summary class="cursor-pointer">{{ node.title || node.id }}</summary>
                <p class="whitespace-pre-wrap">{{ node.content }}</p>
                <p v-for="(path, index) in node.paths" :key="index" class="font-mono text-xs">{{ path }}</p>
                <TaskImages v-if="node.images?.length" :model-value="node.images" readonly gallery />
              </details>
            </template>
          </section>

          <details
            v-if="activeRun.summary"
            :key="`summary-${activeRun.id}`"
            :open="!activeRun.execution"
            class="rounded-card border border-border bg-(--surface) px-4 py-3"
          >
            <summary class="cursor-pointer text-sm font-semibold">
              <UiIcon icon="mdi-clipboard-check-outline" :size="17" color="primary" />
              {{ activeRun.execution ? '全部交付结果' : '最终摘要' }}
            </summary>
            <p class="mt-2 whitespace-pre-wrap text-sm leading-6 wrap-anywhere">{{ activeRun.summary }}</p>
          </details>
        </template>
        <p v-else-if="selectedRunId" role="status" class="p-4 text-sm text-muted-foreground">
          {{ streamError ? '暂时无法读取运行详情' : '正在读取运行详情…' }}
        </p>
        <EmptyState
          v-else
          variant="panel"
          icon="mdi-source-branch"
          title="选择或启动一个编排任务"
          description="从左侧选择运行记录，或在已安装「智能体编排」内置 Skill 的客户端中发起对话。"
        />
      </div>

      <RunEventTimeline :events="events" :streaming="runStreaming" :nodes="activeRun?.graph?.nodes" />
    </section>

    <section v-show="activeTab === 'designer'" class="space-y-3">
      <div class="flex flex-wrap items-end gap-2 rounded-card border border-border bg-(--surface) p-3.5">
        <UiSelect
          v-if="flows.length"
          class="min-w-0 flex-[1_1_12rem]"
          label="已保存编排"
          :items="flowOptions"
          :model-value="currentFlowId"
          :disabled="locked || reloadRequired"
          @update:model-value="handleSelectFlow"
        />
        <UiInput
          v-model="flowName"
          class="min-w-0 flex-[1_1_14rem]"
          label="编排名称"
          placeholder="例如：新功能研发流程"
          maxlength="200"
          :disabled="locked"
        />
        <div class="flex flex-wrap items-center gap-2">
          <UiButton
            size="small"
            variant="outlined"
            prepend-icon="mdi-folder-open"
            :disabled="locked"
            @click="addCard('workspace')"
          >
            + 工作区
          </UiButton>
          <UiButton
            size="small"
            variant="outlined"
            prepend-icon="mdi-robot-outline"
            :disabled="locked"
            @click="addCard('agent')"
          >
            + 智能体
          </UiButton>
          <UiButton size="small" variant="outlined" prepend-icon="mdi-text" :disabled="locked" @click="addCard('task')">
            + 任务
          </UiButton>
          <UiButton
            size="small"
            variant="text"
            prepend-icon="mdi-plus"
            :disabled="locked || reloadRequired"
            @click="changeDraft(resetDraft)"
          >
            新建画布
          </UiButton>
          <UiButton
            v-if="currentFlowId"
            size="small"
            variant="text"
            color="error"
            prepend-icon="mdi-delete"
            :disabled="locked || reloadRequired || !!conflict"
            @click="askDeleteFlow"
          >
            删除
          </UiButton>
          <UiButton
            size="small"
            color="primary"
            variant="flat"
            prepend-icon="mdi-content-save"
            :disabled="locked || reloadRequired || !!conflict"
            @click="handleSaveFlow"
          >
            保存编排
          </UiButton>
          <FlowTransfer
            :key="`templates-${auth.generation}`"
            :draft="draft"
            :agents="agents"
            :dirty="dirty"
            :disabled="locked || reloadRequired"
            @imported="importDraft"
          />
          <LaunchFlow
            :key="`launch-${auth.generation}`"
            :draft="draft"
            :flow-id="currentFlowId"
            :disabled="locked"
            @launched="onLaunch"
            @busy="launching = $event"
            @unconfirmed="unconfirmed = $event"
          />
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span v-if="dirty" class="font-medium text-warning">有未保存的修改</span>
        <span v-if="uploads.size" role="status">图片上传中…</span>
        <span>启动将使用当前画布，可能修改本机文件并产生模型费用。未绑定工作区时使用网关用户的主目录。</span>
        <details class="w-full">
          <summary class="cursor-pointer py-1 text-primary">设置启动参数</summary>
          <p v-pre class="leading-6">
            在任务文本、路径或模型中填写 {{ 名称 }}。支持 {{目录:path}}、{{模型:model}}、{{数量:number}} 和
            {{开关:boolean}}。同名参数只需填写一次。
          </p>
        </details>
      </div>
      <AgentFlowCanvas
        :key="`designer-${auth.generation}`"
        v-model:nodes="nodes"
        v-model:edges="edges"
        :inert="saving || loadingEditor || launching"
        flow-id="designer-canvas"
        :agents="agents"
        @upload="onUpload"
        @remove-node="removeNode"
        @invalid-link="message => showToast(message, 'warning')"
      />
    </section>

    <DraftGuard
      :key="auth.generation"
      :dirty="dirty || unconfirmed || reloadRequired"
      :busy="saving || launching || uploads.size > 0"
    />
    <ConfirmDialog v-bind="confirmDialog" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import UiTabs from '@/shared/ui/navigation/Tabs.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import { useAuthStore } from '@/shared/stores/auth'
import { apiErrorText } from '@/shared/services/http'
import { formatShortDateTime } from '@/shared/utils/datetime'
import AgentFlowCanvas from '@/features/agentflow/components/AgentFlowCanvas.vue'
import ExecutionPanel from '@/features/agentflow/components/ExecutionPanel.vue'
import RelayPolicy from '@/features/agentflow/components/RelayPolicy.vue'
import LaunchFlow from '@/features/agentflow/components/LaunchFlow.vue'
import FlowTransfer from '@/features/agentflow/components/FlowTransfer.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import type { AgentRun } from '@/types/agent-flow'
import RunEventTimeline from '@/features/agentflow/components/RunEventTimeline.vue'
import TaskImages from '@/features/agentflow/components/TaskImages.vue'
import { useAgentRuns } from '@/features/agentflow/composables/useAgentRuns'
import { useAgentFlowEditor } from '@/features/agentflow/composables/useAgentFlowEditor'
import { agentAvailability, runStatusMeta } from '@/features/agentflow/utils/graph'

const activeTab = ref<'monitor' | 'designer'>('monitor')
const auth = useAuthStore()
const { askConfirm, cancelConfirm, dialog: confirmDialog } = useConfirm()
const { showToast } = useToast()

const {
  runs,
  selectedRunId,
  activeRun,
  reloadRun,
  events,
  loadingRuns,
  runsError,
  streamError,
  catalogStreaming,
  runStreaming,
  startCatalogStream,
  upsert,
  removeRun
} = useAgentRuns()

const {
  agents,
  flows,
  draft,
  importDraft,
  dirty,
  loading: loadingEditor,
  saving,
  reloadRequired,
  conflict,
  error: editorError,
  currentFlowId,
  flowName,
  nodes,
  edges,
  loadAll,
  resetDraft,
  selectFlow,
  addCard,
  removeNode,
  saveCurrentFlow,
  deleteCurrentFlow
} = useAgentFlowEditor()

const uploads = ref(new Set<string>())
const launching = ref(false)
const unconfirmed = ref(false)
const locked = computed(() => saving.value || loadingEditor.value || launching.value || uploads.value.size > 0)
function onUpload(id: string, busy: boolean) {
  if (busy) uploads.value.add(id)
  else uploads.value.delete(id)
}
function onLaunch(run: AgentRun) {
  if (!upsert(run)) {
    showToast('该次运行记录已删除，请核对运行列表。', 'warning')
    return
  }
  selectedRunId.value = run.id
  activeTab.value = 'monitor'
}
function changeDraft(action: () => void) {
  if (locked.value) return
  if (!dirty.value) return action()
  askConfirm({ title: '切换画布', message: '当前画布有未保存的修改，确定放弃吗？', confirmText: '放弃修改', action })
}
const flowOptions = computed(() => flows.value.map(item => ({ title: item.name, value: item.id })))

function handleSelectFlow(value: unknown) {
  if (typeof value !== 'string') return
  const target = flows.value.find(item => item.id === value)
  if (target) changeDraft(() => selectFlow(target))
}

async function handleRefreshAgents() {
  if (await loadAll(true)) showToast('已刷新本机智能体检测结果', 'success')
}

async function handleSaveFlow() {
  try {
    if (await saveCurrentFlow()) showToast('编排已保存', 'success')
  } catch (cause) {
    showToast(apiErrorText(cause), 'error')
  }
}

function askDeleteFlow() {
  askConfirm({
    title: '删除编排',
    message: `确定删除编排「${flowName.value || '未命名'}」吗？该操作不可撤销。`,
    confirmText: '删除',
    confirmColor: 'error',
    action: async () => {
      try {
        if (await deleteCurrentFlow()) showToast('编排已删除', 'success')
      } catch (cause) {
        showToast(apiErrorText(cause), 'error')
      }
    }
  })
}

function askDeleteRun(runId: string, force = false) {
  askConfirm({
    title: '删除运行记录',
    message: force
      ? '该运行尚未结束或属于归档记录。删除只会移除本机监控记录并释放编排占用，不会删除原生会话或撤销已执行修改，确定删除吗？'
      : '确定删除该次运行记录及全部事件流吗？',
    confirmText: '删除',
    confirmColor: 'error',
    action: async () => {
      try {
        if (await removeRun(runId, force)) showToast('运行记录已删除', 'success')
      } catch (cause) {
        showToast(apiErrorText(cause), 'error')
      }
    }
  })
}

watch(
  () => auth.generation,
  () => {
    cancelConfirm()
    uploads.value.clear()
    launching.value = false
    unconfirmed.value = false
  },
  { flush: 'sync' }
)

onMounted(() => {
  void loadAll()
  startCatalogStream()
})
</script>
