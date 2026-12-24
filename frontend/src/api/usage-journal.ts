// 使用日志与森林专注空间 API：复用统一 HTTP 基础层。
import { apiJSON, apiRequest } from '@/shared/services/http'
import type {
  ForestDay,
  ForestEvent,
  ForestEventFeed,
  ForestScene,
  ForestTimer,
  ForestTree,
  ForestWorld
} from '@/types/forest'
import type { JournalDay, JournalDetail, JournalStatus } from '@/types/usage-journal'

export const usageJournalApi = {
  status: () => apiRequest<JournalStatus>('/usage-journal/status'),
  calendar: (year: number) => apiRequest<JournalDay[]>(`/usage-journal/calendar?year=${year}`),
  day: (date: string) => apiRequest<JournalDetail>(`/usage-journal/days/${encodeURIComponent(date)}`),
  enable: (timeZone: string) => apiJSON<JournalStatus>('/usage-journal/enable', 'POST', { timeZone })
}

export const forestApi = {
  world: () => apiRequest<ForestWorld>('/forest/world'),
  timer: () => apiRequest<ForestTimer>('/forest/timer'),
  command: (action: string, minutes: number, revision: number) =>
    apiJSON<ForestTimer>('/forest/timer', 'POST', { action, minutes, revision }),
  visit: () => apiRequest<null>('/forest/visit', { method: 'POST' }),
  recover: (tree: ForestTree) =>
    apiJSON<null>(`/forest/trees/${tree.id}/recover`, 'POST', { revision: tree.conditionRevision }),
  events: (after = 0) => apiRequest<ForestEventFeed>(`/forest/events?after=${after}`),
  event: (id: string) => apiRequest<ForestEvent>(`/forest/events/${encodeURIComponent(id)}`),
  tree: (id: number) => apiRequest<ForestTree>(`/forest/trees/${id}`),
  scene: (since?: number) =>
    apiRequest<ForestScene | null>(`/forest/scene${since === undefined ? '' : `?since=${since}`}`),
  autoBreak: (action: 'snooze' | 'enable' | 'disable', revision: number) =>
    apiJSON<ForestTimer>('/forest/auto-break', 'POST', { action, revision }),
  day: (date: string, after = 0) => apiRequest<ForestDay>(`/forest/days/${encodeURIComponent(date)}?after=${after}`),
  treeEdit: (id: number, input: { name?: string; style?: number; x?: number; y?: number; accessory?: string }) =>
    apiJSON<null>(`/forest/trees/${id}`, 'PATCH', input),
  redeem: (id: string) => apiRequest<null>(`/forest/ornaments/${encodeURIComponent(id)}`, { method: 'POST' })
}
