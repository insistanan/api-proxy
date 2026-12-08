import { apiRequest } from '@/shared/services/http'
import type { PromptSnippet, PromptSnippetInput, PromptImportResult, SharedPrompt } from '@/types/prompt-library'

export const promptsApi = {
  list: (signal?: AbortSignal) => apiRequest<PromptSnippet[]>('/prompt-library', { signal }),
  create: (input: PromptSnippetInput) => apiRequest<PromptSnippet>('/prompt-library', { method: 'POST', body: JSON.stringify(input) }),
  update: (entry: PromptSnippet) => apiRequest<PromptSnippet>(`/prompt-library/${encodeURIComponent(entry.id)}`, { method: 'PUT', body: JSON.stringify(entry) }),
  remove: (entry: PromptSnippet) => apiRequest<null>(`/prompt-library/${encodeURIComponent(entry.id)}?updatedAt=${encodeURIComponent(entry.updatedAt)}`, { method: 'DELETE' }),
  import: (prompts: SharedPrompt[]) => apiRequest<PromptImportResult>('/prompt-library/import', { method: 'POST', body: JSON.stringify({ prompts }) })
}
