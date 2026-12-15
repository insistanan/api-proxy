import { apiJSON, apiRequest, apiStreamRequest } from '@/shared/services/http'
import type { MemoEdit, MemoEntry } from '@/types/memo'

const attachmentPath = (id: string, attachment: string) =>
  `/memos/${encodeURIComponent(id)}/attachments/${encodeURIComponent(attachment)}`

export const memoApi = {
  list: (signal?: AbortSignal) => apiRequest<MemoEntry[]>('/memos', { signal }),
  save: (id: string | undefined, entry: MemoEdit, files: File[], signal?: AbortSignal) => {
    const body = new FormData()
    body.append('entry', JSON.stringify(entry))
    for (const file of files) body.append('files', file)
    return apiRequest<MemoEntry>(id ? `/memos/${encodeURIComponent(id)}` : '/memos', {
      method: id ? 'PUT' : 'POST',
      body,
      signal
    })
  },
  remove: (entry: MemoEntry, signal?: AbortSignal) =>
    apiRequest<void>(`/memos/${encodeURIComponent(entry.id)}?revision=${encodeURIComponent(entry.revision)}`, {
      method: 'DELETE',
      signal
    }),
  attachment: (id: string, attachment: string, signal?: AbortSignal) =>
    apiStreamRequest(`${attachmentPath(id, attachment)}?preview=true`, { signal }),
  open: (id: string, attachment: string, signal?: AbortSignal) =>
    apiJSON<void>(`${attachmentPath(id, attachment)}/open`, 'POST', {}, { signal })
}
