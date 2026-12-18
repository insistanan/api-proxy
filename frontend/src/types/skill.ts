// Skills 管理类型：本地托管、备份与远程检索。

export interface SkillLocation {
  error?: string
  key: string
  agent: string
  path: string
  sourceType: string
  readOnly: boolean
  exists: boolean
}

export type SkillLanguage = 'zh' | 'en'

export interface ManagedSkill {
  locationKey: string
  agent: string
  name: string
  displayName?: string
  language?: SkillLanguage
  hasTranslation?: boolean
  translatedName?: string
  translatedDescription?: string
  translationLanguage?: SkillLanguage
  note?: string
  group?: string
  description: string
  path: string
  size: number
  modifiedAt: string
  valid: boolean
  issue?: string
  sourceType: string
  repository?: string
  readOnly: boolean
}

export interface SkillUpdate {
  name: string
  repository: string
  installed: string
  latest?: string
  upstreamUrl?: string
  status: 'available' | 'current' | 'local-modified' | 'error'
  localModified: boolean
  revision?: string
  changes?: Array<{ path: string; kind: 'added' | 'modified' | 'deleted' }>
  localChanges?: SkillUpdate['changes']
  error?: string
}

export interface SkillTranslationTask {
  id: string
  running: boolean
  current: string
  index: number
  total: number
  status: 'running' | 'cancelling' | 'completed' | 'failed' | 'cancelled' | 'timeout'
  remaining: number
  succeeded: number
  skipped: number
  failures: Array<{ name: string; error: string }>
}

export interface SkillSyncReport {
  synced: number
  removed: number
  skipped: number
  errors?: string[]
}

export interface SkillsResponse {
  locations: SkillLocation[]
  skills: ManagedSkill[]
  manifest?: Record<string, string[]>
  managedAgents?: string[]
}

export interface SkillBackup {
  found: boolean
  translated?: string
  translatedName?: string
  translatedDescription?: string
  translationLanguage?: SkillLanguage
  path?: string
  createdAt?: string
  model?: string
  channelName?: string
}

export interface SkillSearchResult {
  id: string
  skillId: string
  name: string
  source: string
  installs: number
  repositoryUrl?: string
  skillsUrl?: string
}

export interface SkillSearchResponse {
  query: string
  searchType: string
  skills: SkillSearchResult[]
}

export interface RemoteSkillFile {
  path: string
  size: number
}

export interface RemoteSkillPreview {
  id: string
  name: string
  description: string
  source: string
  repositoryUrl: string
  skillUrl: string
  commit: string
  license?: string
  files: RemoteSkillFile[]
  containsScripts: boolean
}

export interface OfficialSkillItem {
  id: string
  name: string
  version: string
  installed: string
  revision: string
  update: boolean
  conflict: boolean
  conflictReason?: 'unmanaged' | 'modified' | ''
  projectPath?: string
  existingTargets?: string[]
  requirements: string
}

export interface OfficialSkillInstallPayload {
  id: string
  revision: string
  targets: string[]
  overwrite: boolean
}
