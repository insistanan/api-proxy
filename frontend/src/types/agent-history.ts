export type LocalAgent = 'claude' | 'codex' | 'opencode' | 'pi' | 'dsh'
export interface LocalSession {
  key: string
  agent: LocalAgent
  id: string
  title: string
  project: string
  summary: string
  updated: number
  source: string
  resume?: string
  resumeReason?: string
}
export interface HistorySource {
  agent: LocalAgent
  path: string
  exists: boolean
  errors: string[]
  errorCount: number
}
export interface HistoryListing {
  sessions: LocalSession[]
  sources: HistorySource[]
  counts: Partial<Record<LocalAgent, number>>
  projects: Record<string, number>
  total: number
  offset: number
  limit: number
}
export interface HistoryMatch {
  index: number
  block: number
  offset: number
  length: number
  title: string
}
export interface HistoryDeleteResult {
  message: string
  backup: string
  undo?: string
  committed: boolean
}
export interface HistoryBlock {
  kind: string
  text: string
  name?: string
  callId?: string
  error?: boolean
  more?: boolean
  mediaType?: string
}
export interface HistoryMessage {
  id: string
  role: string
  time?: number
  model?: string
  usage?: Record<string, number>
  blocks: HistoryBlock[]
}
export interface HistoryPage {
  session: LocalSession
  revision: string
  messages: HistoryMessage[]
  turns: Array<{ index: number; title: string }>
  offset: number
  total: number
  notices: string[]
}
