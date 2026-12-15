import type { SearchChannel, SearchOperation, SearchProvider } from '@/types/search'

type Preset = Pick<SearchChannel, 'url' | 'auth' | 'authName' | 'capabilities'> & { title: string }

export const searchProviders: Record<SearchProvider, Preset> = {
  deepseek: {
    title: 'DeepSeek',
    url: 'https://api.deepseek.com',
    auth: 'bearer',
    authName: '',
    capabilities: ['search', 'read']
  },
  exa: {
    title: 'Exa',
    url: 'https://api.exa.ai',
    auth: 'header',
    authName: 'x-api-key',
    capabilities: ['search', 'read']
  },
  tavily: {
    title: 'Tavily',
    url: 'https://api.tavily.com',
    auth: 'bearer',
    authName: '',
    capabilities: ['search', 'read']
  },
  brave: {
    title: 'Brave Search',
    url: 'https://api.search.brave.com',
    auth: 'header',
    authName: 'X-Subscription-Token',
    capabilities: ['search']
  },
  searxng: { title: 'SearXNG', url: '', auth: 'none', authName: '', capabilities: ['search'] },
  custom: { title: '自定义 HTTP', url: '', auth: 'bearer', authName: '', capabilities: ['search', 'read'] }
}

export const operationTitles: Record<SearchOperation, string> = { search: '搜索', read: '读取正文' }

export const standardTemplate = JSON.stringify(
  {
    version: 1,
    search: {
      method: 'POST',
      path: '/search',
      body: { q: '{{query}}', size: '{{limit}}' },
      response: { items: 'data.hits', title: 'name', url: 'link', snippet: 'summary' }
    },
    read: {
      method: 'GET',
      path: '/read',
      params: { target: '{{url}}' },
      response: { content: 'data.text', title: 'data.title' }
    }
  },
  null,
  2
)

export const duckDuckGoTemplate = JSON.stringify(
  {
    version: 1,
    search: {
      method: 'GET',
      path: '/search',
      params: { engine: 'duckduckgo', q: '{{query}}' },
      response: { items: 'organic_results', title: 'title', url: 'link', snippet: 'snippet' }
    }
  },
  null,
  2
)

export function providerFields(provider: SearchProvider) {
  const { url, auth, authName, capabilities } = searchProviders[provider]
  return {
    provider,
    url,
    auth,
    authName,
    capabilities: [...capabilities],
    key: '',
    template: provider === 'custom' ? standardTemplate : ''
  }
}

export function newSearchChannel(): SearchChannel {
  const id = Array.from(crypto.getRandomValues(new Uint8Array(8)), v => v.toString(16).padStart(2, '0')).join('')
  return {
    ...providerFields('deepseek'),
    id: 'search-' + id,
    name: '',
    enabled: true,
    tags: [],
    priority: 0,
    instructions: '',
    note: '',
    maxConcurrent: 0
  }
}
