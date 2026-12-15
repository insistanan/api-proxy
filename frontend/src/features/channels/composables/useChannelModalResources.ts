// 渠道弹窗的候选资源：渠道分组与图片理解渠道的加载、去重合并，以及过期请求失效。
import { computed, ref, watch } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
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

  const poolOptions = computed(() =>
    pools.value
      .filter(pool => pool.id !== 'builtin-free')
      .map(pool => ({
        title: pool.id === 'default' ? pool.name : `${pool.name}（匹配 ${pool.modelMatcher}）`,
        value: pool.id
      }))
  )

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
  const visionReads = useLatestLoad(visionChannelsLoading)
  const poolReads = useLatestLoad(poolsLoading)
  watch(
    [() => props.show, () => props.channelType],
    () => {
      visionReads.invalidate(false)
      poolReads.invalidate(false)
    },
    { flush: 'sync' }
  )

  const loadVisionChannels = () => {
    const kind = props.channelType
    visionChannelsError.value = ''
    return visionReads.run(
      () => Promise.all([channelApiByType(kind).getChannels(), channelsApi.getVisionChannels()]),
      ([owned, shared]) => {
        // 按协议与 ID 去重，跨协议候选只来自公用池。
        const merged = new Map<string, Channel>()
        for (const channel of owned.channels || []) {
          if (channel.id) merged.set(`${kind}:${channel.id}`, { ...channel, kind })
        }
        for (const channel of shared.channels || []) {
          if (channel.id) merged.set(`${channel.kind}:${channel.id}`, channel)
        }
        visionChannels.value = Array.from(merged.values())
      },
      error => {
        visionChannels.value = []
        visionChannelsError.value = `加载图片理解渠道失败：${error instanceof Error ? error.message : String(error)}`
      }
    )
  }

  const loadPools = () => {
    poolLoadError.value = ''
    return poolReads.run(
      () => channelsApi.getChannelPools(props.channelType),
      ({ pools: loaded }) => {
        if (!Array.isArray(loaded)) throw new Error('渠道分组响应格式无效')
        pools.value = loaded
        if (!poolOptions.value.some(pool => pool.value === form.poolId)) {
          poolLoadError.value = '所选分组不存在或不可用，请重新选择分组'
        }
      },
      error => {
        pools.value = []
        poolLoadError.value = error instanceof Error ? error.message : '加载分组失败'
      }
    )
  }

  watch(
    () => form.poolId,
    poolId => {
      if (poolOptions.value.some(pool => pool.value === poolId)) poolLoadError.value = ''
    }
  )

  // 协议切换或重新打开弹窗前清空旧候选，避免闪现上一协议的数据。
  const resetResourceState = () => {
    pools.value = []
    visionChannels.value = []
    visionChannelsError.value = ''
    visionChannelsLoading.value = false
  }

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
