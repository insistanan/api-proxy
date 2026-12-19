import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import type { Edge } from '@xyflow/vue'
import { agentFlowApi } from '@/api/agent-flow'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useAuthStore } from '@/shared/stores/auth'
import {
  createEmptyNode,
  createRequestId,
  hasFlowGraph,
  toCanvasEdge,
  toCanvasNode,
  toFlowInput,
  type FlowCanvasNode
} from '@/features/agentflow/utils/graph'
import type { AgentFlow, AgentFlowInput, AgentFlowNodeKind, InstalledAgent } from '@/types/agent-flow'

function isSavedFlow(flow: AgentFlow | undefined): flow is AgentFlow {
  return !!flow?.id && Number.isSafeInteger(flow.updatedAt) && flow.updatedAt > 0 && hasFlowGraph(flow)
}

function useCanvas(defaultAgentId: Ref<string>) {
  const currentFlowId = ref('')
  const currentUpdatedAt = ref(0)
  const flowName = ref('')
  const flowDescription = ref('')
  const nodes = ref<FlowCanvasNode[]>([])
  const edges = ref<Edge[]>([])
  const requestId = ref(createRequestId())
  const { dirty, markSaved } = useDraftSnapshot(draft)

  function draft() {
    return toFlowInput(flowName.value.trim(), flowDescription.value.trim(), nodes.value, edges.value)
  }

  function clear() {
    requestId.value = createRequestId()
    currentFlowId.value = ''
    currentUpdatedAt.value = 0
    flowName.value = ''
    flowDescription.value = ''
    nodes.value = []
    edges.value = []
    markSaved()
  }

  function resetDraft() {
    clear()
    const ws = createEmptyNode('workspace', 40, 120)
    const ag = createEmptyNode('agent', 360, 100, defaultAgentId.value)
    const tk = createEmptyNode('task', 710, 100)
    nodes.value = [ws, ag, tk]
    edges.value = [toCanvasEdge({ source: ws.id, target: ag.id }), toCanvasEdge({ source: ag.id, target: tk.id })]
    markSaved()
  }

  function fill(graph: AgentFlowInput) {
    flowName.value = graph.name
    flowDescription.value = graph.description ?? ''
    nodes.value = graph.nodes.map(toCanvasNode)
    edges.value = graph.edges.map(toCanvasEdge)
  }

  function importDraft(graph: AgentFlowInput) {
    clear()
    fill(graph)
  }

  function selectFlow(flow: AgentFlow) {
    importDraft(flow)
    currentFlowId.value = flow.id
    currentUpdatedAt.value = flow.updatedAt
    markSaved()
  }

  function reconcile(flow: AgentFlow | undefined, submitted?: string) {
    const local = draft()
    if (!flow) {
      if (!currentFlowId.value) return ''
      importDraft(local)
      return '原编排已不在列表中，当前内容已保留为新草稿。'
    }
    const remote = toFlowInput(
      flow.name,
      flow.description ?? '',
      flow.nodes.map(toCanvasNode),
      flow.edges.map(toCanvasEdge)
    )
    const saved = JSON.stringify(remote)
    if (saved === JSON.stringify(local) || (submitted === undefined && !dirty.value && currentFlowId.value)) {
      selectFlow(flow)
    } else if (saved === submitted) {
      // 断线期间又编辑过：仅以已核实的提交更新基线，不丢弃之后的改动。
      selectFlow(flow)
      fill(local)
    }
    return ''
  }

  function addCard(kind: AgentFlowNodeKind) {
    const xMap: Record<AgentFlowNodeKind, number> = { workspace: 40, agent: 360, task: 710 }
    const y = Math.max(
      100,
      ...nodes.value.filter(node => node.data.kind === kind).map(node => node.position.y + Number(node.height) + 32)
    )
    nodes.value = [...nodes.value, createEmptyNode(kind, xMap[kind], y, defaultAgentId.value)]
  }

  function removeNode(nodeId: string) {
    nodes.value = nodes.value.filter(item => item.id !== nodeId)
    edges.value = edges.value.filter(edge => edge.source !== nodeId && edge.target !== nodeId)
  }

  return {
    clear,
    requestId,
    currentUpdatedAt,
    currentFlowId,
    flowName,
    flowDescription,
    nodes,
    edges,
    draft,
    dirty,
    resetDraft,
    importDraft,
    selectFlow,
    reconcile,
    addCard,
    removeNode
  }
}

export function useAgentFlowEditor() {
  const auth = useAuthStore()
  const agents = ref<InstalledAgent[]>([])
  const flows = ref<AgentFlow[]>([])
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')
  const canvas = useCanvas(computed(() => agents.value.find(item => item.managed)?.id ?? ''))
  const { dirty, nodes, currentFlowId, currentUpdatedAt, requestId, selectFlow, resetDraft } = canvas
  const pendingWrite = ref<{ submitted?: string }>()
  const reloadRequired = computed(() => !!pendingWrite.value)
  const savedFlow = computed(() => flows.value.find(flow => flow.id === (currentFlowId.value || requestId.value)))
  const conflict = computed(() =>
    savedFlow.value && savedFlow.value.updatedAt !== currentUpdatedAt.value ? savedFlow.value : undefined
  )
  let loadController: AbortController | undefined
  let disposed = false

  async function loadAll(forceAgents = false) {
    if (saving.value) return
    loadController?.abort()
    const controller = new AbortController()
    loadController = controller
    const generation = auth.generation
    loading.value = true
    error.value = ''
    try {
      const [agentList, flowList] = await Promise.all([
        agentFlowApi.listAgents(forceAgents, controller.signal),
        agentFlowApi.listFlows(controller.signal)
      ])
      if (auth.generation !== generation || controller.signal.aborted) return
      if (!Array.isArray(agentList)) throw new Error('未收到客户端列表，请重新检测')
      if (!Array.isArray(flowList) || !flowList.every(isSavedFlow)) throw new Error('画布列表不完整，请重新读取')
      agents.value = agentList
      flows.value = flowList
      if (!currentFlowId.value && !nodes.value.length && !dirty.value && !pendingWrite.value) {
        if (flowList.length) selectFlow(flowList[0])
        else resetDraft()
      } else {
        error.value = canvas.reconcile(savedFlow.value, pendingWrite.value?.submitted)
      }
      pendingWrite.value = undefined
      return true
    } catch (cause) {
      if (auth.generation !== generation || controller.signal.aborted) return
      error.value = apiErrorText(cause)
    } finally {
      if (loadController === controller) loading.value = false
    }
  }

  async function write(action: () => Promise<AgentFlow | undefined>, input?: AgentFlowInput) {
    if (saving.value || loading.value || reloadRequired.value || conflict.value) return false
    const generation = auth.generation
    const id = currentFlowId.value
    saving.value = true
    error.value = ''
    try {
      const saved = await action()
      if (disposed || generation !== auth.generation) return false
      if (input) {
        if (!isSavedFlow(saved) || saved.id !== (id || requestId.value) || saved.updatedAt <= currentUpdatedAt.value) {
          throw new Error('保存响应缺少匹配的画布或新修订号')
        }
        flows.value = [saved, ...flows.value.filter(item => item.id !== saved.id)]
        selectFlow(saved)
      } else {
        flows.value = flows.value.filter(item => item.id !== id)
        if (flows.value.length) selectFlow(flows.value[0])
        else resetDraft()
      }
      return true
    } catch (cause) {
      if (disposed || generation !== auth.generation) return false
      const stale = cause instanceof ApiError && [404, 409].includes(cause.status)
      if (
        cause instanceof ApiError &&
        !cause.committed &&
        !stale &&
        cause.status >= 400 &&
        cause.status < 500 &&
        cause.status !== 408
      )
        throw cause
      pendingWrite.value = { submitted: input && JSON.stringify(input) }
      error.value = `${stale ? '画布版本已变化' : '写入结果未确认'}。请重新读取画布列表，核对后再操作。${apiErrorText(cause)}`
      return false
    } finally {
      if (generation === auth.generation) saving.value = false
    }
  }

  function saveCurrentFlow() {
    const input = canvas.draft()
    if (!input.name) throw new Error('请填写编排名称')
    return write(
      () =>
        currentFlowId.value
          ? agentFlowApi.updateFlow({
              ...input,
              id: currentFlowId.value,
              createdAt: 0,
              updatedAt: currentUpdatedAt.value
            })
          : agentFlowApi.createFlow(input, requestId.value),
      input
    )
  }

  function deleteCurrentFlow() {
    if (!currentFlowId.value) return false
    return write(async () => {
      await agentFlowApi.deleteFlow(currentFlowId.value, currentUpdatedAt.value)
      return undefined
    })
  }

  watch(
    () => auth.generation,
    () => {
      loadController?.abort()
      agents.value = []
      flows.value = []
      error.value = ''
      loading.value = false
      saving.value = false
      pendingWrite.value = undefined
      canvas.clear()
    },
    { flush: 'sync' }
  )
  watch([() => auth.generation, () => auth.isAuthenticated], ([, active]) => {
    if (active) void loadAll()
  })
  onScopeDispose(() => {
    disposed = true
    loadController?.abort()
  })

  return {
    ...canvas,
    agents,
    flows,
    loadingAgents: loading,
    loadingFlows: loading,
    saving,
    reloadRequired,
    conflict,
    error,
    loadAll,
    saveCurrentFlow,
    deleteCurrentFlow
  }
}
