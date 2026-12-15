import type { LocalAgent } from '@/types/agent-history'
export type PluginAgent = LocalAgent
export interface PluginEntry {
  id: string
  name: string
  version: string
  description: string
  marketplace: string
  scope: string
  distribution?: 'bundled' | 'runtime'
  installed: boolean
  enabled: boolean
  manageable: boolean
  installable: boolean
  removable: boolean
  updateable: boolean
  reason?: string
  revision?: string
}
export interface PluginMarket {
  name: string
  source: string
  removable: boolean
  bundled?: boolean
}
export interface RuntimeEntry {
  entryId: string
  moduleName: string
  enabled: boolean
  fiberPhase: 'pending' | 'loading' | 'active' | 'failed' | 'unloading' | null
  diagnostic?: string
}
export interface RuntimeBundle {
  name: string
  rows: Array<{ entryId?: string; moduleName: string }>
}
export interface PluginRuntime {
  id?: string
  connected: boolean
  address?: string
  error?: string
  unconfirmed?: string
  entries: RuntimeEntry[]
  bundles: RuntimeBundle[]
}
export interface PluginListing {
  installed: PluginEntry[]
  available: PluginEntry[]
  markets: PluginMarket[]
  profiles: string[]
  profile: string
  notices: string[]
  revision: string
  runtime?: PluginRuntime
  discovery?: { query: string; offset: number; total: number }
}
export interface PluginTask {
  id: string
  agent: PluginAgent
  profile: string
  runtime: boolean
  operation: string
  state: 'running' | 'complete' | 'failed' | 'cancelled'
  message: string
  error?: string
  committed: boolean
  started: number
  application?: string
  nativeRequestId?: string
}
export interface PluginVersion {
  version: string
  publishedAt?: string
  tags: string[]
  prerelease: boolean
  deprecated?: string
  bundle: boolean
  incompatible?: { name: string; version: string; runtimeVersion: string; requirements: Record<string, string> }
}
export interface PluginVersions {
  status: 'listed' | 'refused'
  installed: string
  registry: string | null
  versions: PluginVersion[]
  omitted: number
  problem?: string
  reason?: string
}
