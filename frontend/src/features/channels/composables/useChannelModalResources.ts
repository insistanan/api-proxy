// 渠道弹窗的候选资源：渠道分组与图片理解渠道的加载、去重合并，以及过期请求失效。
import { computed, onUnmounted, ref, watch } from 'vue'
import type { Channel, ChannelPool } from '@/types'
import { channelApiByType, channelsApi } from '@/features/channels/services/channels'

import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import type { ChannelModalProps } from '@/features/channels/composables/useChannelModal'
import type { ApiTab } from '@/features/channels/services/channel-api'

interface UseChannelModalResourcesDeps {
  props: ChannelModalProps
  form: ChannelFormState
  protocolLabel: (kind: ApiTab) => string
}

export function useChannelModalResources({ props, form, protocolLabel }: UseChannelModalResourcesDeps) {
  const visionChannels = ref<Channel[]>([])
  const visionChannelsLoading = ref(false)
  const visionChannelsError = ref('')
  const pools = ref<ChannelPool[]>([])
  const poolsLoading = ref(false)
  const poolLoadError = ref('')

  const poolOptions = computed(() => pools.value.filter(pool => pool.id !== 'builtin-free').map(pool => ({
    title: pool.id === 'default' ? pool.name : `${pool.name}（匹配 ${pool.modelMatcher}）`,
    value: pool.id
  })))

  const visionChannelOptions = computed(() => {
    const currentChannelID = props.channel?.id
    const options: Array<{ title: string; value: string }> = []
    for (const channel of visionChannels.value) {
      const { id, name, serviceType } = channel
      if (!id || id === currentChannelID || !channel.visionCapable || channel.status !== 'active') continue

      const kind = channel.kind ?? props.channelType
      const sameProtocol = kind === props.channelType
      const samePool = (channel.poolId || 'default') === form.poolId
      // 公用纯图片理解渠道可跨协议选择；其余渠道仍限本协议当前分组。
      if (!channel.excludeFromConversation && !(sameProtocol && samePool)) continue

      const scope = sameProtocol ? '' : `${protocolLabel(kind)} · `
      options.push({ title: `${name}（${scope}${serviceType}）`, value: id })
    }
    return options
  })

  const visionLayerChannelError = computed(() => {
    if (visionChannelsError.value) return visionChannelsError.value
    if (form.visionLayerEnabled && !form.visionLayerChannelId) {
      return '启用图片理解层后必须选择图片理解渠道'
    }
    return ''
  })

  // 每次切换协议或关闭弹窗都使旧请求失效，避免迟到响应覆盖当前候选。
  let resourceRevision = 0
  watch([() => props.show, () => props.channelType], () => {
    resourceRevision++
  }, { flush: 'sync' })

  const loadVisionChannels = async () => {
    const revision = resourceRevision
    const kind = props.channelType
    visionChannelsLoading.value = true
    visionChannelsError.value = ''
    try {
      const [owned, shared] = await Promise.all([
        channelApiByType(kind).getChannels(),
        channelsApi.getVisionChannels()
      ])
      if (revision !== resourceRevision) return
      // 合并本协议渠道（用于同分组选择）与跨协议公用池；按协议 + ID 去重。
      const merged = new Map<string, Channel>()
      for (const channel of owned.channels || []) {
        if (!channel.id) continue
        merged.set(`${kind}:${channel.id}`, { ...channel, kind })
      }
      for (const channel of shared.channels || []) {
        if (!channel.id) continue
        merged.set(`${channel.kind}:${channel.id}`, channel)
      }
      visionChannels.value = Array.from(merged.values())
    } catch (error) {
      if (revision !== resourceRevision) return
      visionChannels.value = []
      visionChannelsError.value = `加载图片理解渠道失败：${error instanceof Error ? error.message : String(error)}`
    } finally {
      if (revision === resourceRevision) visionChannelsLoading.value = false
    }
  }

  const loadPools = async () => {
    const revision = resourceRevision
    const kind = props.channelType
    poolsLoading.value = true
    poolLoadError.value = ''
    try {
      const response = await channelsApi.getChannelPools(kind)
      if (revision !== resourceRevision) return
      if (!Array.isArray(response.pools)) throw new Error('渠道分组响应格式无效')
      pools.value = response.pools
      if (!poolOptions.value.some(pool => pool.value === form.poolId)) {
        poolLoadError.value = '所选分组不存在或不可用，请重新选择分组'
      }
    } catch (error) {
      if (revision !== resourceRevision) return
      pools.value = []
      poolLoadError.value = error instanceof Error ? error.message : '加载分组失败'
    } finally {
      if (revision === resourceRevision) poolsLoading.value = false
    }
  }

  watch(() => form.poolId, poolId => {
    if (poolOptions.value.some(pool => pool.value === poolId)) poolLoadError.value = ''
  })

  // 协议切换或重新打开弹窗前清空旧候选，避免闪现上一协议的数据。
  const resetResourceState = () => {
    pools.value = []
    visionChannels.value = []
    visionChannelsError.value = ''
    visionChannelsLoading.value = false
  }

  onUnmounted(() => {
    resourceRevision++
  })

  return {
    visionChannelsError,
    visionChannelsLoading,
    poolsLoading,
    poolLoadError,
    poolOptions,
    visionChannelOptions,
    visionLayerChannelError,
    loadVisionChannels,
    loadPools,
    resetResourceState
  }
}
