<template>
  <div role="group" aria-label="节点操作" class="flex flex-wrap items-end gap-2">
    <UiSelect
      v-if="nodes.length"
      class="min-w-0 flex-[1_1_12rem]"
      label="定位节点"
      :items="nodeOptions"
      :model-value="selectedNode?.id"
      :disabled="busy"
      @update:model-value="focusNode"
    />
    <UiButton size="small" variant="text" :disabled="busy || !selectedNode" @click="editOpen = true">编辑节点</UiButton>
    <UiButton v-if="selectedEdge" size="small" color="error" :disabled="busy" @click="unlink(selectedEdge.id)"
      >删除连线</UiButton
    >
    <UiButton size="small" prepend-icon="mdi-plus" variant="outlined" :disabled="busy" @click="add()"
      >添加节点</UiButton
    >
  </div>
  <AppDialog v-if="selectedNode" v-model="editOpen" title="编辑节点">
    <UiInput v-model="selectedNode.data.title" label="节点标题" maxlength="200" :disabled="busy" />
    <UiTextarea v-model="selectedNode.data.content" label="节点内容" class="mt-3" :rows="10" :disabled="busy" />
    <template #actions><UiButton color="primary" @click="editOpen = false">返回画布</UiButton></template>
  </AppDialog>
  <div
    ref="panel"
    class="chain-canvas relative isolate overflow-hidden rounded-card border border-border bg-muted/25"
    :inert="busy"
  >
    <ContextMenuRoot :modal="false">
      <ContextMenuTrigger
        as="div"
        class="size-full"
        :disabled="busy"
        @contextmenu.capture="prepareMenu"
        @pointerdown.capture="prepareTouchMenu"
      >
        <VueFlow
          v-model:nodes="nodes"
          v-model:edges="edges"
          :pro-options="{ hideAttribution: true }"
          fit-view
          :fit-view-options="fitOptions"
          :min-zoom="0.15"
          :max-zoom="2"
          :delete-key-code="null"
          :connect-on-click="true"
          :connection-radius="25"
          :aria-label-config="labels"
          @connect="connect"
          @connect-end="connectionEnded"
          @click-connect-end="connectionEnded"
        >
          <Background :gap="22" :size="1.1" />
          <Controls :show-interactive="false" :fit-view-options="fitOptions" />
          <template #node-prompt="{ id, data, selected }">
            <NodeResizer
              v-if="selected"
              :node-id="id"
              color="var(--primary)"
              :min-width="224"
              :min-height="120"
              :max-width="2048"
              :max-height="2048"
            />
            <article
              class="flex size-full flex-col rounded-lg border bg-(--surface) text-foreground shadow-sm transition-[border-color,box-shadow] focus-within:border-primary focus-within:ring-2 focus-within:ring-primary/15"
              :class="selected ? 'border-primary ring-2 ring-primary/15' : 'border-border hover:border-primary/50'"
            >
              <Handle
                type="target"
                :position="Position.Left"
                :is-valid-connection="canLink"
                title="输入 · 可接收多个上游节点"
                :aria-label="`节点 ${numbers.get(id)} 输入`"
              />
              <header class="flex items-center gap-1 border-b border-border/80 px-2 py-1.5 text-muted-foreground">
                <UiIcon icon="mdi-drag-vertical" :size="18" />
                <span class="pr-1 text-xs font-semibold tabular-nums text-primary">{{ numbers.get(id) }}</span>
                <input
                  v-model="data.title"
                  aria-label="节点标题"
                  placeholder="标题（可选）"
                  maxlength="200"
                  class="nodrag min-w-0 flex-1 bg-transparent text-sm font-semibold text-foreground outline-none placeholder:font-normal placeholder:text-muted-foreground"
                />
                <div class="nodrag flex">
                  <TooltipButton
                    icon="mdi-content-copy"
                    text="复制正文"
                    aria-label="复制正文"
                    :disabled="!data.content"
                    @click="copyText(data.content, '正文已复制')"
                  />
                  <TooltipButton icon="mdi-delete" text="删除节点" aria-label="删除节点" @click="emit('remove', id)" />
                </div>
              </header>
              <textarea
                v-model="data.content"
                aria-label="节点内容"
                placeholder="提示词或预期产出"
                class="nodrag nowheel nopan min-h-0 w-full flex-1 resize-none bg-transparent px-4 py-3 text-sm leading-6 outline-none placeholder:text-muted-foreground"
              ></textarea>
              <Handle
                type="source"
                :position="Position.Right"
                :is-valid-connection="canLink"
                title="输出 · 可连接多个下游节点"
                :aria-label="`节点 ${numbers.get(id)} 输出`"
              />
            </article>
          </template>
        </VueFlow>
      </ContextMenuTrigger>
      <ContextMenuPortal>
        <ContextMenuContent
          class="menu-surface z-[200010] min-w-44 rounded-card border border-border p-1 text-sm text-popover-foreground shadow-popover"
          :collision-padding="8"
          aria-label="画布操作"
          @contextmenu.prevent
        >
          <ContextMenuItem
            v-for="item in actions"
            :key="item.label"
            :disabled="item.disabled"
            class="flex min-h-9 cursor-pointer items-center gap-2 rounded-control px-3 outline-none data-disabled:pointer-events-none data-disabled:opacity-50"
            :class="
              item.danger ? 'text-destructive data-highlighted:bg-destructive/10' : 'data-highlighted:bg-primary/10'
            "
            @select="item.run()"
          >
            <UiIcon :icon="item.icon" :size="16" />{{ item.label }}
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenuPortal>
    </ContextMenuRoot>
  </div>
</template>
<script setup lang="ts">
import { computed, nextTick, ref, shallowRef } from 'vue'
import { ContextMenuContent, ContextMenuItem, ContextMenuPortal, ContextMenuRoot, ContextMenuTrigger } from 'reka-ui'
import {
  Background,
  Controls,
  Handle,
  NodeResizer,
  Position,
  VueFlow,
  setupVueFlow,
  type ConnectEndEvent,
  type Connection,
  type Edge
} from '@xyflow/vue'
import '@xyflow/vue/style.css'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'
import { cardHeight, cardWidth, emptyCard, link, type CardNode } from '@/features/extensions/prompts/utils/promptChain'

defineProps<{ busy: boolean }>()
const emit = defineEmits<{ remove: [id: string] }>()
const nodes = defineModel<CardNode[]>('nodes', { required: true })
const edges = defineModel<Edge[]>('edges', { required: true })
const panel = ref<HTMLDivElement>()
const { copyText } = useClipboard()
const { showToast } = useToast()
const flow = setupVueFlow<CardNode, Edge>()
const editOpen = ref(false)
const selectedNode = computed(() => nodes.value.find(node => node.selected))
const nodeOptions = computed(() =>
  nodes.value.map((node, i) => ({ value: node.id, title: `${i + 1} · ${node.data.title || '未命名节点'}` }))
)
const duration = () => (window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 160)
function focusNode(id: string) {
  const selected = nodes.value.find(node => node.id === id)
  if (!selected) return
  nodes.value = nodes.value.map(node => ({ ...node, selected: node.id === id }))
  void flow.fitView({ ...fitOptions, nodes: [selected], duration: duration() })
}
const fitOptions = { padding: 0.2, maxZoom: 1 }
const labels = {
  'controls.ariaLabel': '画布控制',
  'controls.zoomIn.ariaLabel': '放大',
  'controls.zoomOut.ariaLabel': '缩小',
  'controls.fitView.ariaLabel': '适应画布'
}
const numbers = computed(() => new Map(nodes.value.map((n, i) => [n.id, String(i + 1).padStart(2, '0')])))
const selectedEdge = computed(() => edges.value.find(e => e.selected))

type MenuAction = { label: string; icon: string; run: () => void; disabled?: boolean; danger?: boolean }
const actions = shallowRef<MenuAction[]>([])

function prepareTouchMenu(event: PointerEvent) {
  if (event.pointerType !== 'mouse') prepareMenu(event)
}

function prepareMenu(event: MouseEvent) {
  const target = event.target as Element
  const nodeId = target.closest('.vue-flow__node')?.getAttribute('data-id')
  const edgeId = target.closest('.vue-flow__edge')?.getAttribute('data-id')
  const node = nodes.value.find(n => n.id === nodeId)
  if (node) {
    actions.value = [
      { label: '添加下游节点', icon: 'mdi-source-branch', run: () => add(node) },
      {
        label: '复制正文',
        icon: 'mdi-content-copy',
        disabled: !node.data.content,
        run: () => copyText(node.data.content, '正文已复制')
      },
      { label: '删除节点', icon: 'mdi-delete', danger: true, run: () => emit('remove', node.id) }
    ]
  } else if (edgeId) {
    actions.value = [{ label: '删除连线', icon: 'mdi-delete', danger: true, run: () => unlink(edgeId) }]
  } else {
    const point = flow.screenToFlowPosition({ x: event.clientX, y: event.clientY })
    actions.value = [
      { label: '添加节点', icon: 'mdi-plus', run: () => insert(point.x - cardWidth / 2, point.y - cardHeight / 2) },
      { label: '适应画布', icon: 'mdi-fullscreen', disabled: !nodes.value.length, run: () => flow.fitView(fitOptions) }
    ]
  }
}

// 只在端口校验新连接。VueFlow 的全局校验还会收到已写入草稿的边。
function canLink({ source, target }: Pick<Edge, 'source' | 'target'>) {
  return (
    source !== target &&
    numbers.value.has(source) &&
    numbers.value.has(target) &&
    !edges.value.some(e => e.source === source && e.target === target)
  )
}

function connectionEnded({ connectionState }: ConnectEndEvent) {
  const { isValid, fromHandle, toHandle } = connectionState
  if (isValid || !fromHandle || !toHandle) return
  if (fromHandle.type === toHandle.type) showToast('请连接一个输出端和一个输入端')
  else if (fromHandle.nodeId === toHandle.nodeId) showToast('请选择另一个节点')
  else if (numbers.value.has(fromHandle.nodeId) && numbers.value.has(toHandle.nodeId))
    showToast('这两个节点已有同方向的连线')
  else showToast('节点已删除，请重新选择连接端口')
}

function connect(connection: Connection) {
  if (edges.value.length >= 1000) {
    showToast('每条提示词链最多 1000 条连线', 'info')
    return
  }
  if (canLink(connection)) edges.value = [...edges.value, link(connection)]
}

function unlink(id: string) {
  edges.value = edges.value.filter(e => e.id !== id)
}

function insert(x: number, y: number) {
  if (nodes.value.length >= 200) {
    showToast('每条提示词链最多 200 个节点', 'info')
    return
  }
  const node = emptyCard(x, y)
  nodes.value = [...nodes.value, node]
  return node
}

async function add(source?: CardNode) {
  if (source && edges.value.length >= 1000) {
    showToast('每条提示词链最多 1000 条连线', 'info')
    return
  }
  const rect = panel.value!.getBoundingClientRect()
  const center = flow.screenToFlowPosition({ x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 })
  const anchor = source ?? nodes.value.find(n => n.selected) ?? nodes.value[nodes.value.length - 1]
  const x = anchor ? anchor.position.x + (anchor.width ?? cardWidth) + 96 : center.x - cardWidth / 2
  let y = anchor ? anchor.position.y : center.y - cardHeight / 2
  const column = nodes.value.filter(
    n => n.position.x < x + cardWidth + 42 && n.position.x + (n.width ?? cardWidth) + 42 > x
  )
  for (const n of column.sort((a, b) => a.position.y - b.position.y)) {
    const bottom = n.position.y + (n.height ?? cardHeight)
    if (n.position.y < y + cardHeight + 28 && bottom + 28 > y) y = bottom + 56
  }
  const node = insert(x, y)
  if (!node) return
  if (source) edges.value = [...edges.value, link({ source: source.id, target: node.id })]
  await nextTick()
  const zoom = Math.min(1, rect.width / 340)
  if (anchor && rect.width >= 740) {
    await flow.fitView({ ...fitOptions, nodes: [anchor, node], duration: duration() })
  } else {
    await flow.setCenter(x + cardWidth / 2, y + cardHeight / 2, { zoom, duration: duration() })
  }
}
</script>
<style scoped>
.chain-canvas {
  height: clamp(420px, calc(100dvh - 280px), 880px);
  --xy-background-color: transparent;
  --xy-background-pattern-dots-color: color-mix(in srgb, var(--foreground) 16%, transparent);
  --xy-edge-stroke: color-mix(in srgb, var(--primary) 70%, var(--border));
  --xy-edge-stroke-width: 2;
  --xy-edge-stroke-selected: var(--primary);
  --xy-connectionline-stroke: var(--primary);
  --xy-connectionline-stroke-width: 2;
  --xy-controls-button-background-color: var(--surface);
  --xy-controls-button-background-color-hover: var(--muted);
  --xy-controls-button-color: var(--foreground);
  --xy-controls-button-color-hover: var(--primary);
  --xy-controls-button-border-color: var(--border);
}
.chain-canvas :deep(.vue-flow__resize-control.handle) {
  width: 10px;
  height: 10px;
  border-color: var(--surface);
  border-radius: 3px;
  z-index: 1;
}
.chain-canvas :deep(.vue-flow__resize-control.line::before) {
  content: '';
  position: absolute;
  inset: -5px;
}
.chain-canvas :deep(.vue-flow__resize-control.handle::before) {
  content: '';
  position: absolute;
  inset: -8px;
}
.chain-canvas :deep(.vue-flow__handle) {
  z-index: 2;
  width: 15px;
  height: 15px;
  background: var(--surface);
  border: 3px solid var(--primary);
  transition: box-shadow 150ms;
}
.chain-canvas :deep(.vue-flow__handle::before) {
  content: '';
  position: absolute;
  inset: -12px;
  border-radius: 50%;
}
@media (pointer: coarse) {
  .chain-canvas :deep(.vue-flow__resize-control.handle::before) {
    inset: -18px;
  }
  .chain-canvas :deep(.vue-flow__handle::before) {
    inset: -18px;
  }
}
.chain-canvas :deep(.vue-flow__handle.source) {
  background: var(--primary);
}
.chain-canvas :deep(.vue-flow__handle:hover),
.chain-canvas :deep(.vue-flow__handle.connecting),
.chain-canvas :deep(.vue-flow__handle.connectingfrom) {
  box-shadow: 0 0 0 6px color-mix(in srgb, var(--primary) 18%, transparent);
}
.chain-canvas :deep(.vue-flow__handle.valid) {
  outline: 2px solid var(--primary);
  outline-offset: 4px;
}
.chain-canvas :deep(.vue-flow__handle.connectingto:not(.valid)) {
  border-color: var(--destructive);
  cursor: not-allowed;
}
.chain-canvas :deep(.vue-flow__edge.selected .vue-flow__edge-path) {
  stroke-width: 3;
}
</style>
