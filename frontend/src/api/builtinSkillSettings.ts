import { apiJSON, apiRequest } from '@/shared/services/http'
import type {
  AvailableSource,
  BuiltinSkillId,
  BuiltinSkillSettings,
  LocalConnection
} from '@/types/builtinSkillSettings'

const path = (id: BuiltinSkillId) => '/skills/builtin/' + id

export const builtinSkillSettingsApi = {
  defaults: (signal?: AbortSignal) =>
    apiRequest<LocalConnection>('/skills/connection-defaults', { cache: 'no-store', signal }),
  get: (id: BuiltinSkillId, signal?: AbortSignal) =>
    apiRequest<BuiltinSkillSettings>(path(id) + '/settings', { cache: 'no-store', signal }),
  save: (id: BuiltinSkillId, draft: BuiltinSkillSettings) =>
    apiJSON<BuiltinSkillSettings>(path(id) + '/settings', 'PUT', draft),
  check: (id: BuiltinSkillId, draft: BuiltinSkillSettings, signal?: AbortSignal) =>
    apiJSON<{ models?: string[]; channels?: AvailableSource[] }>(path(id) + '/check', 'POST', draft, { signal })
}
