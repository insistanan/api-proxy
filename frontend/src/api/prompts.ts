import { apiJSON, apiRequest } from '@/shared/services/http'
import type {
  ChainDraft,
  ChainDraftRef,
  PromptChain,
  PromptChainInput,
  PromptSnippet,
  PromptSnippetInput,
  PromptImportResult,
  SharedPrompt
} from '@/types/prompt-library'

const chains = '/prompt-library/chains'
const drafts = '/prompt-library/chain-drafts'
export const promptChainsApi = {
  list: (signal: AbortSignal) => apiRequest<PromptChain[]>(chains, { signal }),
  create: (input: PromptChainInput, draft?: ChainDraftRef) => apiJSON<PromptChain>(chains, 'POST', { ...input, draft }),
  update: (entry: PromptChain, draft?: ChainDraftRef) =>
    apiJSON<PromptChain>(`${chains}/${encodeURIComponent(entry.id)}`, 'PUT', { ...entry, draft }),
  remove: (entry: PromptChain, draft?: ChainDraftRef) => {
    const query = new URLSearchParams({ updatedAt: String(entry.updatedAt) })
    if (draft) {
      query.set('draftId', draft.id)
      query.set('draftUpdatedAt', String(draft.updatedAt))
    }
    return apiRequest<null>(`${chains}/${encodeURIComponent(entry.id)}?${query}`, { method: 'DELETE' })
  },
  listDrafts: (signal: AbortSignal) => apiRequest<ChainDraft[]>(drafts, { signal }),
  saveDraft: (draft: ChainDraft, signal: AbortSignal) => apiJSON<ChainDraftRef>(drafts, 'PUT', draft, { signal }),
  discardDraft: (draft: ChainDraftRef) =>
    apiRequest<null>(`${drafts}/${encodeURIComponent(draft.id)}?updatedAt=${draft.updatedAt}`, { method: 'DELETE' })
}

export const promptsApi = {
  list: (signal?: AbortSignal) => apiRequest<PromptSnippet[]>('/prompt-library', { signal }),
  create: (input: PromptSnippetInput) =>
    apiRequest<PromptSnippet>('/prompt-library', { method: 'POST', body: JSON.stringify(input) }),
  update: (entry: PromptSnippet) =>
    apiRequest<PromptSnippet>(`/prompt-library/${encodeURIComponent(entry.id)}`, {
      method: 'PUT',
      body: JSON.stringify(entry)
    }),
  remove: (entry: PromptSnippet) =>
    apiRequest<null>(
      `/prompt-library/${encodeURIComponent(entry.id)}?updatedAt=${encodeURIComponent(entry.updatedAt)}`,
      { method: 'DELETE' }
    ),
  import: (prompts: SharedPrompt[]) =>
    apiRequest<PromptImportResult>('/prompt-library/import', { method: 'POST', body: JSON.stringify({ prompts }) })
}
