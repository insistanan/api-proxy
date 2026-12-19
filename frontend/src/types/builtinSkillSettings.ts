import type { SearchOperation } from '@/types/search'

export type BuiltinSkillId = 'generate-image' | 'web-research'

export interface BuiltinSkillSettings {
  revision: string
  local: boolean
  url: string
  key: string
  hasKey: boolean
  model: string
  download_proxy: string
  size: string
  quality: string
  format: string
  count: number
  mode: 'quick' | 'standard' | 'deep' | 'explore'
  language: string
  searchId: string
  readId: string
  channels: string[]
  limit: number
  searches: number
  reads: number
  seconds: number
  saveSources: boolean
  saveDir: string
}

export interface LocalConnection {
  url: string
  hasKey: boolean
  models: string[]
  defaultImageModel: string
  researchDir?: string
}

export interface AvailableSource {
  id: string
  name: string
  capabilities: SearchOperation[]
}
