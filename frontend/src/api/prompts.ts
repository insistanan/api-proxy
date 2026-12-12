import { apiRequest } from '@/shared/services/http'
import type { PromptChain, PromptChainInput, PromptSnippet, PromptSnippetInput, PromptImportResult, SharedPrompt } from '@/types/prompt-library'

const chains = '/prompt-library/chains'
export const promptChainsApi = {
  list: (signal: AbortSignal) => apiRequest<PromptChain[]>(chains, { signal }),
  create: (input: PromptChainInput) => apiRequest<PromptChain>(chains, { method: 'POST', body: JSON.stringify(input) }),
  update: (entry: PromptChain) => apiRequest<PromptChain>(`${chains}/${encodeURIComponent(entry.id)}`, { method: 'PUT', body: JSON.stringify(entry) }),
  remove: (entry: PromptChain) => apiRequest<null>(`${chains}/${encodeURIComponent(entry.id)}?updatedAt=${entry.updatedAt}`, { method: 'DELETE' })
}

export const promptsApi = {
  list: (signal?: AbortSignal) => apiRequest<PromptSnippet[]>('/prompt-library', { signal }),
  create: (input: PromptSnippetInput) => apiRequest<PromptSnippet>('/prompt-library', { method: 'POST', body: JSON.stringify(input) }),
  update: (entry: PromptSnippet) => apiRequest<PromptSnippet>(`/prompt-library/${encodeURIComponent(entry.id)}`, { method: 'PUT', body: JSON.stringify(entry) }),
  remove: (entry: PromptSnippet) => apiRequest<null>(`/prompt-library/${encodeURIComponent(entry.id)}?updatedAt=${encodeURIComponent(entry.updatedAt)}`, { method: 'DELETE' }),
  import: (prompts: SharedPrompt[]) => apiRequest<PromptImportResult>('/prompt-library/import', { method: 'POST', body: JSON.stringify({ prompts }) })
}
