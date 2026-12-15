import { apiJSON, apiRequest } from '@/shared/services/http'
import type { AvailableSource, LocalConnection, OfficialId, OfficialSettings } from '@/types/officialSettings'

const path = (id: OfficialId) => '/skills/official/' + id

export const officialSettingsApi = {
  defaults: () => apiRequest<LocalConnection>('/skills/connection-defaults', { cache: 'no-store' }),
  get: (id: OfficialId) => apiRequest<OfficialSettings>(path(id) + '/settings', { cache: 'no-store' }),
  save: (id: OfficialId, draft: OfficialSettings) => apiJSON<OfficialSettings>(path(id) + '/settings', 'PUT', draft),
  check: (id: OfficialId, draft: OfficialSettings) =>
    apiJSON<{ models?: string[]; channels?: AvailableSource[] }>(path(id) + '/check', 'POST', draft)
}
