import type { ApiTab, Channel, ChannelPool } from '@/types'
import { API_TAB_LABELS } from '@/features/channels/services/channel-api'

export interface ChannelSearchResult {
  id: string
  protocol: ApiTab
  protocolLabel: string
  poolName: string
  name: string
  models: string[]
  location: string
}

export function channelAnchorId(protocol: ApiTab, id: string) {
  return `channel-${protocol}-${encodeURIComponent(id)}`
}

function channelLocation(channel: Channel) {
  if (channel.builtinProvider) return '免费分组'
  if (channel.excludeFromConversation) return channel.visionCapable ? '公用纯图片理解池' : '未参与调度的渠道'
  if (channel.status === 'disabled') return '备用渠道'
  return channel.status === 'deprecated' ? '弃用渠道' : ''
}

export function channelSearchResults(
  protocol: ApiTab,
  channels: Channel[],
  pools: ChannelPool[]
): ChannelSearchResult[] {
  const poolNames = new Map<string, string>()
  for (const pool of pools) {
    if (!poolNames.has(pool.id)) poolNames.set(pool.id, pool.name)
  }
  return channels
    .filter(channel => channel.status !== 'deleted')
    .map(channel => {
      if (!channel.id) throw new Error(`渠道“${channel.name}”缺少稳定 ID，无法定位`)
      const poolId = channel.poolId || 'default'
      const poolName = poolNames.get(poolId) ?? `未登记分组（${poolId}）`
      const models = [
        ...new Set(
          [
            channel.defaultModel,
            channel.responsesModel,
            ...Object.keys(channel.modelMapping ?? {}),
            ...Object.values(channel.modelMapping ?? {}).flat()
          ].filter((value): value is string => !!value)
        )
      ]
      return {
        id: channel.id,
        protocol,
        protocolLabel: API_TAB_LABELS[protocol],
        poolName,
        name: channel.name,
        models,
        location: channelLocation(channel)
      }
    })
}

export function filterChannelSearch(results: ChannelSearchResult[], query: string) {
  const tokens = query.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean)
  if (!tokens.length) return results
  const nameMatches: ChannelSearchResult[] = []
  const otherMatches: ChannelSearchResult[] = []
  const matches = (text: string) => tokens.every(token => text.includes(token))

  for (const result of results) {
    const searchable = [result.name, result.protocolLabel, result.poolName, result.location, ...result.models]
      .join(' ')
      .toLocaleLowerCase()
    if (!matches(searchable)) continue
    if (matches(result.name.toLocaleLowerCase())) nameMatches.push(result)
    else otherMatches.push(result)
  }
  return nameMatches.concat(otherMatches)
}
