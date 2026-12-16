import { computed, ref, watch, type Ref } from 'vue'
import type { PluginAgent, PluginEntry, PluginListing } from '@/types/agent-plugins'
import { pluginPicks } from '@/features/extensions/plugins/services/pluginPicks'

interface CatalogOptions {
  agent: Ref<PluginAgent>
  listing: Ref<PluginListing | undefined>
  loading: Ref<boolean>
  error: Ref<string>
  runtimeMode: Ref<boolean>
  discoverReady: Ref<boolean>
}
export function usePluginCatalog({ agent, listing, loading, error, runtimeMode, discoverReady }: CatalogOptions) {
  const tab = ref<'installed' | 'discover' | 'markets'>('installed')
  const bundledOnly = ref(false)
  const query = ref('')
  const page = ref(1)

  const bundledCount = computed(
    () => listing.value?.installed.filter(entry => entry.distribution === 'bundled').length ?? 0
  )
  const searchFilter = computed(() => query.value.trim().toLocaleLowerCase())
  const entries = computed(() => {
    const source =
      tab.value === 'installed' ? listing.value?.installed : discoverReady.value ? listing.value?.available : undefined
    return (
      source?.filter(
        entry =>
          (tab.value !== 'installed' || !bundledOnly.value || entry.distribution === 'bundled') &&
          [entry.id, entry.name, entry.description, entry.marketplace]
            .join(' ')
            .toLocaleLowerCase()
            .includes(searchFilter.value)
      ) ?? []
    )
  })
  const recommendations = computed(() =>
    (pluginPicks[agent.value] ?? [])
      .filter(pick =>
        [pick.name, pick.category, pick.description].join(' ').toLocaleLowerCase().includes(searchFilter.value)
      )
      .map(pick => {
        const matches = (entry: PluginEntry) => pick.ids.includes(packageIdentity(entry.id))
        const installed = listing.value?.installed.filter(matches) ?? []
        const available = discoverReady.value ? (listing.value?.available.filter(matches) ?? []) : []
        return {
          pick,
          installed: installed.find(entry => entry.scope === 'user') ?? installed[0],
          available: available.find(entry => entry.installable)
        }
      })
  )
  const emptyMessage = computed(() => {
    if (loading.value || (!listing.value && !error.value)) return '正在读取原生插件目录…'
    if (error.value && (!listing.value || (tab.value === 'discover' && !discoverReady.value)))
      return '未能读取插件目录，请刷新重试。'
    if (searchFilter.value) return '当前目录没有匹配的插件。'
    if (agent.value === 'opencode')
      return tab.value === 'installed'
        ? '还没有配置插件，可输入 npm 包名或从发现页添加。'
        : '没有匹配的 OpenCode 插件，也可以直接按包名添加。'
    if (tab.value === 'installed') return bundledOnly.value ? '没有捆绑插件。' : '当前范围还没有安装插件。'
    if (agent.value === 'pi') return 'npm 没有返回匹配的 pi 插件，可换一个关键词再搜。'
    if (runtimeMode.value) return '当前运行实例没有可发现的插件。'
    return '当前客户端没有返回可发现的插件。'
  })
  const pages = computed(() => Math.max(1, Math.ceil(entries.value.length / 50)))
  const pageEntries = computed(() => entries.value.slice((page.value - 1) * 50, page.value * 50))
  function packageIdentity(id: string) {
    if (agent.value !== 'pi' || !id.startsWith('npm:')) return id
    const versionSeparator = id.lastIndexOf('@')
    return versionSeparator > 'npm:'.length ? id.slice(0, versionSeparator) : id
  }

  function userInstalled(entry: PluginEntry) {
    if (agent.value === 'opencode') return listing.value?.installed.some(item => item.name === entry.name) ?? false
    return (
      listing.value?.installed.some(installed =>
        agent.value === 'dsh'
          ? installed.name === entry.name && installed.version === entry.version
          : installed.scope === 'user' && packageIdentity(installed.id) === packageIdentity(entry.id)
      ) ?? false
    )
  }

  watch([query, bundledOnly], () => {
    page.value = 1
  })
  watch(pages, value => {
    page.value = Math.min(page.value, value)
  })
  return {
    tab,
    bundledOnly,
    query,
    page,
    entries,
    pageEntries,
    pages,
    bundledCount,
    emptyMessage,
    recommendations,
    userInstalled
  }
}

export type PluginRecommendation = ReturnType<typeof usePluginCatalog>['recommendations']['value'][number]
