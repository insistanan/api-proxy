import { apiJSON } from '@/shared/services/http'
import type { AISearchRequest, AISearchResult } from '@/types/ai'

export const aiApi = {
  search: (request: AISearchRequest, signal: AbortSignal): Promise<AISearchResult> =>
    apiJSON('/ai/search', 'POST', request, { signal })
}
