export interface AISearchItem {
  id: string
  title: string
  content: string
  tags?: string[]
  group?: string
  category?: string
}

export interface AISearchResult {
  selectedIds: string[]
  reasons: Record<string, string>
  answer: string
  semantic?: boolean
  canExpand?: boolean
  docCount?: number
  warning?: string
}

export interface AISearchRequest {
  scope: string
  query: string
  items?: AISearchItem[]
  mode?: string
  candidates?: string[]
  localOnly?: boolean
  expand?: boolean
}

export type AISearch = (request: AISearchRequest, signal: AbortSignal) => Promise<AISearchResult>
