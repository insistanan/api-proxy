import { computed, ref, type Ref } from 'vue'
import type { Channel, ChannelPool } from '@/types'
import { FREE_POOL_ID } from '@/features/channels/services/free-channels'

export type PoolView = ChannelPool & { channels: Channel[] }

export function useChannelPoolDisplay(poolViews: Ref<PoolView[]>) {
  const channelQuery = ref<string | null>('')
  const statusFilter = ref<'all' | 'active' | 'suspended'>('all')
  const isFiltering = computed(() => Boolean((channelQuery.value ?? '').trim()) || statusFilter.value !== 'all')
  const viewMode = ref<'layout' | 'compare'>('layout')
  const comparing = computed(() => viewMode.value === 'compare')
  const priorities = computed(
    () => new Map(poolViews.value.flatMap(pool => pool.channels.map((item, index) => [item.id, index] as const)))
  )
  const collapsedPools = ref(new Set<string>())
  const collapsiblePools = computed(() => poolViews.value.filter(pool => pool.id !== FREE_POOL_ID))
  const allPoolsCollapsed = computed(
    () => collapsiblePools.value.length > 0 && collapsiblePools.value.every(pool => collapsedPools.value.has(pool.id))
  )
  const toggleAllPools = () => {
    collapsedPools.value = allPoolsCollapsed.value ? new Set() : new Set(collapsiblePools.value.map(pool => pool.id))
  }
  const togglePool = (id: string) => {
    const collapsed = new Set(collapsedPools.value)
    if (collapsed.has(id)) collapsed.delete(id)
    else collapsed.add(id)
    collapsedPools.value = collapsed
  }
  function resetFilters() {
    channelQuery.value = ''
    statusFilter.value = 'all'
  }

  const matchesChannelFilter = (channel: Channel) => {
    const status = channel.status || 'active'
    if (statusFilter.value !== 'all' && status !== statusFilter.value) return false
    const keyword = (channelQuery.value ?? '').trim().toLowerCase()
    if (!keyword) return true
    const haystack = [
      channel.name,
      channel.baseUrl,
      ...(channel.baseUrls ?? []),
      channel.serviceType,
      channel.description,
      ...Object.keys(channel.modelMapping ?? {}),
      ...Object.values(channel.modelMapping ?? {})
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return haystack.includes(keyword)
  }

  const visiblePoolViews = computed(() => {
    if (!isFiltering.value) return poolViews.value
    return poolViews.value
      .map(pool => ({
        ...pool,
        channels: pool.id === FREE_POOL_ID ? pool.channels : pool.channels.filter(matchesChannelFilter)
      }))
      .filter(pool => {
        if (pool.id === FREE_POOL_ID) {
          if (statusFilter.value !== 'all') return false
          const keyword = (channelQuery.value ?? '').trim().toLowerCase()
          return !keyword || '免费分组 kilo free'.includes(keyword)
        }
        return pool.channels.length > 0
      })
  })

  const poolColumns = computed(() => {
    const items = visiblePoolViews.value
    if (comparing.value || items.length <= 1) {
      return [items.map((pool, order) => ({ pool, order }))]
    }
    const left: Array<{ pool: PoolView; order: number }> = []
    const right: Array<{ pool: PoolView; order: number }> = []
    let leftWeight = 0
    let rightWeight = 0
    items.forEach((pool, order) => {
      const weight =
        pool.id === FREE_POOL_ID ? 2.2 : collapsedPools.value.has(pool.id) ? 1.4 : 2 + Math.max(1, pool.channels.length)
      if (leftWeight <= rightWeight) {
        left.push({ pool, order })
        leftWeight += weight
      } else {
        right.push({ pool, order })
        rightWeight += weight
      }
    })
    return [left, right]
  })
  return {
    channelQuery,
    statusFilter,
    resetFilters,
    isFiltering,
    viewMode,
    comparing,
    priorities,
    collapsedPools,
    collapsiblePools,
    allPoolsCollapsed,
    toggleAllPools,
    togglePool,
    visiblePoolViews,
    poolColumns
  }
}
