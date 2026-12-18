// 技能管理 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest, apiEndpoint, apiJSON, apiJSONEndpoint } from '@/shared/services/http'
import type {
  OfficialSkillInstallPayload,
  OfficialSkillItem,
  RemoteSkillPreview,
  SkillBackup,
  SkillLanguage,
  SkillSearchResponse,
  SkillSyncReport,
  SkillTranslationTask,
  SkillUpdate,
  SkillsResponse
} from '@/types'

export const skillsApi = {
  // ============== 本机 Skills 管理 API ==============
  getSkills: apiEndpoint<SkillsResponse>('/skills'),

  async getSkillContent(
    locationKey: string,
    name: string,
    signal?: AbortSignal
  ): Promise<{ content: string; path: string; language: SkillLanguage }> {
    return apiJSON('/skills/content', 'POST', { locationKey, name }, { signal })
  },

  async getLatestSkillBackup(locationKey: string, name: string): Promise<SkillBackup> {
    return apiJSON('/skills/backup/latest', 'POST', { locationKey, name })
  },

  async updateSkillNote(name: string, note: string): Promise<{ success: boolean; note: string }> {
    return apiJSON('/skills/note', 'POST', { name, note })
  },

  async setSkillGroup(names: string[], group: string): Promise<{ success: boolean; group: string; names: string[] }> {
    return apiJSON('/skills/group', 'POST', { names, group })
  },

  consolidateSkills: apiEndpoint<{ imported: number; duplicates: number; errors?: string[] }>(
    '/skills/consolidate',
    'POST'
  ),

  async archiveSkill(locationKey: string, name: string, signal?: AbortSignal): Promise<{ archived: boolean }> {
    return apiRequest('/skills/archive', { method: 'POST', body: JSON.stringify({ locationKey, name }), signal })
  },

  async importSkill(
    fileName: string,
    contentBase64: string,
    targets: string[]
  ): Promise<{ success: boolean; name: string }> {
    return apiJSON('/skills/import', 'POST', { fileName, contentBase64, targets })
  },

  async searchSkills(query: string): Promise<SkillSearchResponse> {
    return apiRequest(`/skills/search?q=${encodeURIComponent(query)}`)
  },

  async inspectRemoteSkill(id: string): Promise<RemoteSkillPreview> {
    return apiJSON('/skills/remote/inspect', 'POST', { id })
  },

  async installRemoteSkill(
    id: string,
    targets: string[],
    commit: string,
    group = ''
  ): Promise<{ success: boolean; name: string; source: string; repositoryUrl: string; commit: string }> {
    return apiJSON('/skills/remote/install', 'POST', { id, targets, commit, group })
  },

  async checkSkillUpdates(signal: AbortSignal): Promise<{ updates: SkillUpdate[] }> {
    return apiRequest('/skills/updates/check', { method: 'POST', signal })
  },

  async applySkillUpdate(
    name: string,
    commit: string,
    revision: string,
    signal: AbortSignal
  ): Promise<{ report: SkillSyncReport }> {
    return apiRequest('/skills/updates/apply', {
      method: 'POST',
      body: JSON.stringify({ name, commit, revision }),
      signal
    })
  },

  async copySkill(
    locationKey: string,
    name: string,
    targets: string[]
  ): Promise<{ success: boolean; name: string; targets: string[] }> {
    return apiJSON('/skills/copy', 'POST', { locationKey, name, targets })
  },

  async toggleSkillAgent(
    name: string,
    agent: string,
    enabled: boolean
  ): Promise<{ success: boolean; manifest: Record<string, string[]> }> {
    return apiJSON('/skills/toggle', 'POST', { name, agent, enabled })
  },

  syncSkills: apiEndpoint<{ success: boolean; report: SkillSyncReport }>('/skills/sync', 'POST'),

  async deleteSkill(locationKey: string, name: string): Promise<void> {
    await apiJSON('/skills', 'DELETE', { locationKey, name })
  },

  getSkillTranslation: apiEndpoint<{ task: SkillTranslationTask | null }>('/skills/translation'),

  async cancelSkillTranslation(taskId: string): Promise<{ task: SkillTranslationTask }> {
    return apiRequest(`/skills/translation/${encodeURIComponent(taskId)}`, { method: 'DELETE' })
  },

  startSkillTranslation: apiJSONEndpoint<
    { channelId: string; protocol: string; model: string; names?: string[] },
    { task: SkillTranslationTask }
  >('/skills/translation', 'POST'),

  backupSkill: apiJSONEndpoint<
    {
      locationKey: string
      name: string
      original: string
      translated: string
      model?: string
      channelName?: string
      automatic?: boolean
    },
    {
      success: boolean
      path: string
      translatedName: string
      translatedDescription: string
      translationLanguage: SkillLanguage
    }
  >('/skills/backup', 'POST'),

  getOfficialSkills: apiEndpoint<OfficialSkillItem[]>('/skills/official'),

  installOfficialSkill: apiJSONEndpoint<OfficialSkillInstallPayload, unknown>('/skills/official/install', 'POST')
}
