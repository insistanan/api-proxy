import { reactive } from 'vue'
import { MarkerType, type Edge, type Node } from '@xyflow/vue'
import type { ChainNode, PromptChainInput } from '@/types/prompt-library'

export type CardNode = Node<Pick<ChainNode, 'title' | 'content'>, 'prompt'>

export function card({ id, title, content, x, y }: ChainNode): CardNode {
  // VueFlow 会对节点本身执行 markRaw，文本编辑仍需触发草稿快照更新。
  return { id, type: 'prompt', position: { x, y }, data: reactive({ title, content }) }
}

export function chainItemId() {
  return Array.from(crypto.getRandomValues(new Uint32Array(4)), n => n.toString(16)).join('-')
}

export function emptyCard(x = 0, y = 0) {
  return card({ id: chainItemId(), x, y, title: '', content: '' })
}

export function link({ source, target }: Pick<Edge, 'source' | 'target'>): Edge {
  return {
    id: `${source}:${target}`, source, target,
    markerEnd: { type: MarkerType.ArrowClosed, color: 'var(--primary)', width: 18, height: 18 },
    interactionWidth: 24
  }
}

export function toChain(name: string, nodes: CardNode[], edges: Edge[]): PromptChainInput {
  return {
    name,
    nodes: nodes.map(({ id, data, position }) => ({
      id, x: position.x, y: position.y, title: data.title, content: data.content
    })),
    edges: edges.map(({ source, target }) => ({ source, target }))
  }
}
