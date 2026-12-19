<template>
  <div class="agent-flow-canvas relative isolate overflow-hidden rounded-card border border-border bg-muted/25">
    <div v-if="!readonly && selectedEdge" class="absolute top-3 right-3 z-10">
      <UiButton
        size="x-small"
        color="error"
        variant="flat"
        prepend-icon="mdi-delete"
        @click="removeEdge(selectedEdge.id)"
      >
        删除连线
      </UiButton>
    </div>
    <VueFlow
      :id="flowId"
      v-model:nodes="nodesModel"
      v-model:edges="edgesModel"
      :pro-options="{ hideAttribution: true }"
      fit-view
      :fit-view-options="fitOptions"
      :min-zoom="0.2"
      :max-zoom="1.8"
      :nodes-draggable="!readonly"
      :nodes-connectable="!readonly"
      :elements-selectable="!readonly"
      :connect-on-click="!readonly"
      :delete-key-code="null"
      :connection-radius="26"
      @connect="handleConnect"
    >
      <Background :gap="22" :size="1.1" />
      <Controls :show-interactive="false" :fit-view-options="fitOptions" />

      <template #node-workspace="{ id, data, selected }">
        <article
          class="flex size-full flex-col rounded-lg border bg-(--surface) text-foreground shadow-sm transition-[border-color,box-shadow]"
          :class="selected ? 'border-primary ring-2 ring-primary/15' : 'border-border hover:border-primary/50'"
        >
          <header class="flex items-center gap-1.5 border-b border-border/80 bg-muted/40 px-2.5 py-1.5">
            <UiIcon icon="mdi-folder-open" :size="16" color="warning" />
            <span class="text-xs font-semibold text-muted-foreground">工作区</span>
            <input
              v-model="data.title"
              :readonly="readonly"
              aria-label="工作区名称"
              placeholder="工作区"
              maxlength="200"
              class="nodrag min-w-0 flex-1 bg-transparent text-sm font-semibold text-foreground outline-none placeholder:font-normal placeholder:text-muted-foreground"
            />
            <TooltipButton
              v-if="!readonly"
              icon="mdi-delete"
              text="删除工作区卡片"
              aria-label="删除工作区卡片"
              @click="emit('remove-node', id)"
            />
          </header>
          <div class="nodrag flex flex-1 flex-col justify-center gap-1.5 px-3 py-2.5">
            <label class="text-[11px] font-medium text-muted-foreground">执行目录</label>
            <input
              v-model="data.workspacePath"
              :readonly="readonly"
              aria-label="工作区路径"
              placeholder="例如 D:\code\project"
              maxlength="1000"
              class="w-full rounded-control border border-input bg-background/70 px-2.5 py-1.5 font-mono text-xs text-foreground outline-none focus:border-primary"
            />
          </div>
          <Handle
            type="source"
            :position="Position.Right"
            :is-valid-connection="isValidConnection"
            title="连接到智能体或任务"
            aria-label="工作区输出端口"
          />
        </article>
      </template>

      <template #node-agent="{ id, data, selected }">
        <article
          class="flex size-full flex-col rounded-lg border bg-(--surface) text-foreground shadow-sm transition-[border-color,box-shadow]"
          :class="selected ? 'border-primary ring-2 ring-primary/15' : 'border-border hover:border-primary/50'"
        >
          <Handle
            type="target"
            :position="Position.Left"
            :is-valid-connection="isValidConnection"
            title="接收工作区或上游产出"
            aria-label="智能体输入端口"
          />
          <header class="flex items-center gap-1.5 border-b border-border/80 bg-primary/5 px-2.5 py-1.5">
            <UiIcon icon="mdi-robot-outline" :size="16" color="primary" />
            <span class="text-xs font-semibold text-primary">智能体</span>
            <input
              v-model="data.title"
              :readonly="readonly"
              aria-label="智能体卡片标题"
              placeholder="智能体"
              maxlength="200"
              class="nodrag min-w-0 flex-1 bg-transparent text-sm font-semibold text-foreground outline-none placeholder:font-normal placeholder:text-muted-foreground"
            />
            <TooltipButton
              v-if="!readonly"
              icon="mdi-delete"
              text="删除智能体卡片"
              aria-label="删除智能体卡片"
              @click="emit('remove-node', id)"
            />
          </header>
          <div class="nodrag nowheel flex flex-1 flex-col gap-2 px-3 py-2.5 text-xs">
            <div class="space-y-1">
              <div class="flex items-center justify-between gap-2">
                <label class="text-[11px] font-medium text-muted-foreground">客户端</label>
                <span v-if="agentVersionLabel(data.agentId)" class="text-[11px] text-muted-foreground">
                  {{ agentVersionLabel(data.agentId) }}
                </span>
              </div>
              <select
                :value="data.agentId"
                :disabled="readonly"
                aria-label="选择智能体客户端"
                class="w-full rounded-control border border-input bg-background/70 px-2 py-1.5 text-xs text-foreground outline-none focus:border-primary disabled:opacity-80"
                @change="onAgentChange(data, $event)"
              >
                <option value="">请选择可调度的智能体</option>
                <option v-for="item in agents" :key="item.id" :value="item.id" :disabled="!item.managed">
                  {{ item.displayName }}{{ item.managed ? ` (v${item.version})` : `（${agentAvailability(item)}）` }}
                </option>
              </select>
            </div>
            <div class="space-y-1">
              <label class="text-[11px] font-medium text-muted-foreground">起始模型 ID</label>
              <input
                v-model="data.model"
                :readonly="readonly"
                :list="`agent-models-${id}`"
                aria-label="模型 ID"
                placeholder="留空使用客户端默认模型"
                class="w-full rounded-control border border-input bg-background/70 px-2 py-1.5 font-mono text-xs text-foreground outline-none focus:border-primary"
              />
              <datalist :id="`agent-models-${id}`">
                <option v-for="model in modelOptionsFor(data.agentId)" :key="model.id" :value="model.id">
                  {{ model.name || model.id }}
                </option>
              </datalist>
            </div>
            <div class="space-y-1">
              <label class="text-[11px] font-medium text-muted-foreground">思考等级</label>
              <select
                v-model="data.thinkingLevel"
                :disabled="readonly"
                aria-label="思考等级"
                class="w-full rounded-control border border-input bg-background/70 px-2 py-1.5 text-xs text-foreground outline-none focus:border-primary disabled:opacity-80"
              >
                <option v-for="level in thinkingOptionsFor(data.agentId, data.model)" :key="level" :value="level">
                  {{ level }}{{ level === 'high' ? '（默认）' : '' }}
                </option>
              </select>
            </div>
          </div>
          <Handle
            type="source"
            :position="Position.Right"
            :is-valid-connection="isValidConnection"
            title="连接到任务卡片形成结合"
            aria-label="智能体输出端口"
          />
        </article>
      </template>

      <template #node-task="{ id, data, selected }">
        <article
          class="flex size-full flex-col rounded-lg border bg-(--surface) text-foreground shadow-sm transition-[border-color,box-shadow]"
          :class="taskBorderClass(selected)"
        >
          <Handle
            type="target"
            :position="Position.Left"
            :is-valid-connection="isValidConnection"
            title="接收智能体绑定或上游任务产出"
            aria-label="任务输入端口"
          />
          <header class="flex items-center gap-1.5 border-b border-border/80 px-2.5 py-1.5">
            <UiIcon icon="mdi-text" :size="16" color="secondary" />
            <span class="text-xs font-semibold text-muted-foreground">任务</span>
            <input
              v-model="data.title"
              :readonly="readonly"
              aria-label="任务标题"
              placeholder="任务标题"
              maxlength="200"
              class="nodrag min-w-0 flex-1 bg-transparent text-sm font-semibold text-foreground outline-none placeholder:font-normal placeholder:text-muted-foreground"
            />
            <UiBadge
              v-if="readonly && statusBadge"
              :color="statusBadge.color"
              :prepend-icon="statusBadge.icon"
              size="x-small"
            >
              {{ statusBadge.label }}
            </UiBadge>
            <TooltipButton
              v-if="!readonly"
              icon="mdi-delete"
              text="删除任务卡片"
              aria-label="删除任务卡片"
              @click="emit('remove-node', id)"
            />
          </header>
          <TaskFields
            :data="data"
            :readonly="readonly"
            :agent="boundAgent(id)"
            @busy="value => emit('upload', id, value)"
          />
          <Handle
            type="source"
            :position="Position.Right"
            :is-valid-connection="isValidConnection"
            title="连接到下游结合的输入"
            aria-label="任务输出端口"
          />
        </article>
      </template>
    </VueFlow>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { Background, Controls, Handle, Position, VueFlow, type Connection, type Edge } from '@xyflow/vue'
import '@xyflow/vue/style.css'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import TaskFields from '@/features/agentflow/components/TaskFields.vue'
import type { AgentModelOption, AgentRunStatus, InstalledAgent } from '@/types/agent-flow'
import {
  DEFAULT_THINKING_LEVEL,
  agentAvailability,
  inferEdgeKind,
  runStatusMeta,
  toCanvasEdge,
  type FlowCanvasNode,
  type FlowCardData
} from '@/features/agentflow/utils/graph'

const props = withDefaults(
  defineProps<{
    flowId: string
    nodes: FlowCanvasNode[]
    edges: Edge[]
    agents: InstalledAgent[]
    readonly?: boolean
    runStatus?: AgentRunStatus
  }>(),
  { readonly: false }
)

const emit = defineEmits<{
  'update:nodes': [value: FlowCanvasNode[]]
  'update:edges': [value: Edge[]]
  'remove-node': [nodeId: string]
  'invalid-link': [reason: string]
  upload: [id: string, busy: boolean]
}>()

const fitOptions = { padding: 0.2, maxZoom: 1 }

const nodesModel = computed({
  get: () => props.nodes,
  set: value => emit('update:nodes', value)
})

const edgesModel = computed({
  get: () => props.edges,
  set: value => emit('update:edges', value)
})

const agentById = computed(() => new Map(props.agents.map(item => [item.id, item])))
const statusBadge = computed(() => (props.runStatus ? runStatusMeta(props.runStatus) : null))
const selectedEdge = computed(() => props.edges.find(edge => edge.selected) ?? null)

function removeEdge(edgeId: string) {
  emit(
    'update:edges',
    props.edges.filter(edge => edge.id !== edgeId)
  )
}

function taskBorderClass(selected: boolean): string {
  if (props.readonly && props.runStatus === 'running') return 'border-primary ring-2 ring-primary/20'
  if (props.readonly && props.runStatus === 'waiting_decision') return 'border-warning ring-2 ring-warning/20'
  if (props.readonly && props.runStatus === 'failed') return 'border-destructive ring-2 ring-destructive/20'
  return selected ? 'border-primary ring-2 ring-primary/15' : 'border-border hover:border-primary/50'
}

function agentVersionLabel(agentId: string): string {
  const info = agentById.value.get(agentId)
  if (!info) return ''
  return info.managed && info.version ? `v${info.version}` : agentAvailability(info)
}

function boundAgent(id: string) {
  const agent = props.nodes.find(
    node => node.data.kind === 'agent' && props.edges.some(edge => edge.source === node.id && edge.target === id)
  )
  return agent && agentById.value.get(agent.data.agentId)
}

function modelOptionsFor(agentId: string): AgentModelOption[] {
  return agentById.value.get(agentId)?.models ?? []
}

function thinkingOptionsFor(agentId: string, modelId: string): string[] {
  const info = agentById.value.get(agentId)
  const modelLevels = info?.models.find(item => item.id === modelId)?.thinkingLevels
  const base = modelLevels?.length
    ? modelLevels
    : info?.thinkingLevels?.length
      ? info.thinkingLevels
      : ['low', 'medium', 'high']
  return [...new Set([...base, DEFAULT_THINKING_LEVEL, 'default'])]
}

function onAgentChange(data: FlowCardData, event: Event) {
  const target = event.target
  if (!(target instanceof HTMLSelectElement)) return
  data.agentId = target.value
  if (!data.thinkingLevel) data.thinkingLevel = DEFAULT_THINKING_LEVEL
}

function isValidConnection(connection: Pick<Connection, 'source' | 'target'>): boolean {
  if (!connection.source || !connection.target || connection.source === connection.target) return false
  const sourceNode = props.nodes.find(item => item.id === connection.source)
  const targetNode = props.nodes.find(item => item.id === connection.target)
  const kind = inferEdgeKind(sourceNode?.data.kind, targetNode?.data.kind)
  if (!kind) return false
  return !props.edges.some(edge => edge.source === connection.source && edge.target === connection.target)
}

function handleConnect(connection: Connection) {
  if (props.readonly || !connection.source || !connection.target) return
  const sourceNode = props.nodes.find(item => item.id === connection.source)
  const targetNode = props.nodes.find(item => item.id === connection.target)
  const kind = inferEdgeKind(sourceNode?.data.kind, targetNode?.data.kind)
  if (!kind) {
    emit('invalid-link', '请按 工作区 → 智能体 → 任务 绑定，或将任务连向下游任务/智能体')
    return
  }
  if (props.edges.some(edge => edge.source === connection.source && edge.target === connection.target)) return
  const next = toCanvasEdge({ source: connection.source, target: connection.target, kind })
  emit('update:edges', [...props.edges, next])
}
</script>

<style scoped>
.agent-flow-canvas {
  height: clamp(22rem, 58vh, 42rem);
}
</style>
