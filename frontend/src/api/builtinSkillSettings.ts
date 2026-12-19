import { apiJSON, apiRequest } from '@/shared/services/http'
import type {
  AvailableSource,
  BuiltinSkillId,
  BuiltinSkillSettings,
  LocalConnection
} from '@/types/builtinSkillSettings'

const path = (id: BuiltinSkillId) => '/skills/builtin/' + id

export const builtinSkillSettingsApi = {
  defaults: () => apiRequest<LocalConnection>('/skills/connection-defaults', { cache: 'no-store' }),
  get: (id: BuiltinSkillId) => apiRequest<BuiltinSkillSettings>(path(id) + '/settings', { cache: 'no-store' }),
  save: (id: BuiltinSkillId, draft: BuiltinSkillSettings) =>
    apiJSON<BuiltinSkillSettings>(path(id) + '/settings', 'PUT', draft),
  check: (id: BuiltinSkillId, draft: BuiltinSkillSettings) =>
    apiJSON<{ models?: string[]; channels?: AvailableSource[] }>(path(id) + '/check', 'POST', draft)
}
