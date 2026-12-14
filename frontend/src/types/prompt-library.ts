export interface PromptSnippetInput {
  title: string
  content: string
  tags: string[]
  pinned: boolean
}

export interface PromptSnippet extends PromptSnippetInput {
  id: string
  createdAt: number
  updatedAt: number
}

export type SharedPrompt = Pick<PromptSnippetInput, 'title' | 'content' | 'tags'>

export interface ChainNode {
  id: string
  title: string
  content: string
  x: number
  y: number
  width?: number
  height?: number
}

export interface PromptChainInput {
  name: string
  isTemplate?: boolean
  nodes: ChainNode[]
  edges: { source: string; target: string }[]
}

export interface PromptChain extends PromptChainInput {
  id: string
  updatedAt: number
}

export interface ChainDraftRef {
  id: string
  updatedAt: number
}

export interface ChainDraft extends ChainDraftRef {
  chainId: string
  baseRevision: number
  graph: PromptChainInput
}

export interface PromptImportResult {
  entries: PromptSnippet[]
  added: number
  skipped: number
}
