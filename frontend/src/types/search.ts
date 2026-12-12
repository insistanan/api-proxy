export type SearchOperation = 'search' | 'read'
export type SearchProvider = 'deepseek' | 'exa' | 'tavily' | 'brave' | 'searxng' | 'custom'

export interface SearchChannel {
  id: string
  name: string
  provider: SearchProvider
  enabled: boolean
  url: string
  auth: 'bearer' | 'header' | 'query' | 'none'
  authName: string
  key: string
  priority: number
  tags: string[]
  instructions: string
  note: string
  capabilities: SearchOperation[]
  template: string
  maxConcurrent: number
}

export interface SearchDefaults {
  defaultSearchId: string
  defaultReadId: string
  maxResults: number
  maxChars: number
  timeoutSeconds: number
}

export interface SearchConfig extends SearchDefaults {
  revision: string
  channels: SearchChannel[]
}
