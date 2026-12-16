import { computed, ref, watch, onBeforeUnmount } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { ApiError } from '@/shared/services/http'
import type { Channel, ApiTab } from '@/types'
import { channelsApi } from '@/features/channels/services/channels'
import { useChannelStore } from '@/features/channels/stores/channel'
import type { PoolView } from '@/features/channels/composables/useChannelPoolDisplay'

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))
const isActiveOrSuspended = (channel: Channel) => ['active', 'suspended'].includes(channel.status || 'active')

function groupChannels(channels: Channel[]) {
  const members = new Map<string, Channel[]>()
  for (const channel of channels) {
    if (channel.excludeFromConversation || !isActiveOrSuspended(channel)) continue
    const poolId = channel.poolId || 'default'
    const group = members.get(poolId)
    if (group) group.push(channel)
    else members.set(poolId, [channel])
  }
  return members
}

interface LayoutEmit {
  (event: 'error', message: string): void
  (event: 'success', message: string): void
}

export function useChannelPoolLayout(props: { channels: Channel[]; channelType: ApiTab }, emit: LayoutEmit) {
  const channelStore = useChannelStore()
  const pools = computed(() => channelStore.channelPoolsMap[props.channelType])
  const loading = ref(false)
  const layoutSaving = ref(false)
  const poolViews = ref<PoolView[]>([])
  let layoutSaveTimer: ReturnType<typeof setTimeout> | null = null
  let layoutRevision = 0
  let submittedLayoutRevision = 0
  let disposed = false
  const poolError = ref('')
  const refreshOrder = ref(false)
  const poolReads = useLatestLoad(loading)
  let poolLoad: Promise<void> | undefined
  const loadPools = () =>
    (poolLoad = poolReads.run(
      async () => {
        const kind = props.channelType
        if (refreshOrder.value) await channelStore.refreshChannels(kind)
        await channelStore.refreshChannelPools(kind)
      },
      () => {
        poolError.value = ''
        refreshOrder.value = false
        if (layoutRevision !== submittedLayoutRevision) scheduleLayoutSave()
      },
      error => {
        poolError.value = `加载渠道分组失败：${errorMessage(error)}`
      }
    ))

  onBeforeUnmount(() => {
    disposed = true
    if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
  })
  watch(
    () => props.channelType,
    () => {
      if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
      layoutSaveTimer = null
      submittedLayoutRevision = ++layoutRevision
      poolError.value = ''
      refreshOrder.value = false
      void loadPools()
    }
  )

  const syncPoolViews = () => {
    if (layoutSaving.value || layoutSaveTimer || layoutRevision !== submittedLayoutRevision) return
    const members = groupChannels(props.channels)
    poolViews.value = pools.value.map(pool => ({
      ...pool,
      channels: (members.get(pool.id) ?? [])
        .slice()
        .sort((left, right) => (left.priority || left.index + 1) - (right.priority || right.index + 1))
    }))
  }
  // 分组只依赖成员、状态和顺序，延迟、密钥、映射等变化不需要重建整个拖拽列表。
  watch(
    [
      pools,
      () =>
        props.channels.map(channel => [
          channel,
          channel.id,
          channel.index,
          channel.poolId,
          channel.status,
          channel.excludeFromConversation,
          channel.priority
        ])
    ],
    syncPoolViews,
    { immediate: true }
  )

  const saveLayout = async () => {
    if (layoutSaving.value) return false
    if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
    layoutSaveTimer = null
    const revision = layoutRevision
    submittedLayoutRevision = revision
    const kind = props.channelType
    layoutSaving.value = true
    let committed = false
    try {
      const layout = poolViews.value.map(pool => ({
        poolId: pool.id,
        channelIds: pool.channels.map(channel => {
          if (!channel.id) throw new Error(`渠道 ${channel.name} 缺少稳定 ID`)
          return channel.id
        })
      }))
      await channelsApi.saveChannelPoolLayout(kind, layout)
      committed = true
      emit('success', '分组故障转移顺序已保存')
    } catch (error) {
      committed = error instanceof ApiError && !!error.committed
      emit(
        'error',
        committed
          ? `${errorMessage(error)}（布局已写入，请刷新核对，请勿重复提交）`
          : `保存分组布局失败：${errorMessage(error)}`
      )
    }
    try {
      if (committed) await channelStore.refreshChannels(kind)
    } catch (error) {
      if (kind === props.channelType) {
        refreshOrder.value = true
        poolError.value = `顺序已写入，读取失败：${errorMessage(error)}`
      }
    } finally {
      layoutSaving.value = false
      if (kind === props.channelType && revision !== layoutRevision) {
        if (!poolError.value) scheduleLayoutSave()
      } else if (!committed || !poolError.value) syncPoolViews()
    }
    return committed
  }

  const scheduleLayoutSave = () => {
    if (disposed) return
    layoutRevision++
    if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
    layoutSaveTimer = setTimeout(() => {
      layoutSaveTimer = null
      if (!layoutSaving.value) void saveLayout()
    }, 0)
  }

  const moveChannel = (source: PoolView, from: number, target: PoolView, before: string) => {
    const [channel] = source.channels.splice(from, 1)
    const to = before ? target.channels.findIndex(item => item.id === before) : target.channels.length
    target.channels.splice(to, 0, channel)
  }

  return {
    pools,
    poolViews,
    loading,
    layoutSaving,
    poolError,
    loadPools,
    waitForLoad: () => poolLoad,
    saveLayout,
    scheduleLayoutSave,
    moveChannel
  }
}
