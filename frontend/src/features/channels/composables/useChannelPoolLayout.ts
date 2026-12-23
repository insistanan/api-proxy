import { computed, ref, watch, onScopeDispose } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { ApiError } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { requiresSettingsReload } from '@/api/settings'
import type { Channel, ApiTab } from '@/types'
import { channelsApi } from '@/features/channels/services/channels'
import { useChannelStore } from '@/features/channels/stores/channel'
import type { PoolView } from '@/features/channels/composables/useChannelPoolDisplay'

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))
const isActiveOrSuspended = (channel: Channel) => channel.status === 'active' || channel.status === 'suspended'

function groupChannels(channels: Channel[]) {
  const members = new Map<string, Channel[]>()
  for (const channel of channels) {
    if (channel.excludeFromConversation || !isActiveOrSuspended(channel)) continue
    const poolId = channel.poolId
    const group = members.get(poolId)
    if (group) group.push(channel)
    else members.set(poolId, [channel])
  }
  return members
}

function poolLayout(pools: PoolView[]) {
  return pools.map(pool => ({
    poolId: pool.id,
    channelIds: pool.channels.map(channel => {
      if (!channel.id) throw new Error(`渠道 ${channel.name} 缺少稳定 ID`)
      return channel.id
    })
  }))
}

function moveChannel(source: PoolView, from: number, target: PoolView, before: string) {
  const [channel] = source.channels.splice(from, 1)
  const to = before ? target.channels.findIndex(item => item.id === before) : target.channels.length
  target.channels.splice(to, 0, channel)
}

interface LayoutEmit {
  (event: 'error', message: string): void
  (event: 'success', message: string): void
}

export function useChannelPoolLayout(props: { channels: Channel[]; channelType: ApiTab }, emit: LayoutEmit) {
  const channelStore = useChannelStore()
  const session = useAuthStore().requestSignal
  const pools = computed(() => channelStore.channelPoolsMap[props.channelType])
  const loading = ref(false)
  const layoutSaving = ref(false)
  const poolViews = ref<PoolView[]>([])
  let layoutSaveTimer: ReturnType<typeof setTimeout> | null = null
  let generation = 0
  let disposed = false
  const poolError = ref('')
  let refreshOrder = false
  const poolReads = useLatestLoad(loading)
  let poolLoad: Promise<void> | undefined
  async function loadPools() {
    if (disposed || layoutSaving.value) return
    const kind = props.channelType
    poolLoad = poolReads.run(
      async signal => {
        if (refreshOrder) await channelStore.refreshChannels(kind)
        if (!signal.aborted) await channelStore.refreshChannelPools(kind)
      },
      () => {
        poolError.value = ''
        if (refreshOrder) {
          refreshOrder = false
          syncPoolViews()
        }
      },
      error => {
        poolError.value = `加载渠道分组失败：${errorMessage(error)}`
      }
    )
    return poolLoad
  }

  function resetLayout() {
    generation++
    if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
    layoutSaveTimer = null
    poolReads.invalidate()
    layoutSaving.value = false
    refreshOrder = false
    poolError.value = ''
    poolViews.value = []
  }
  function dispose() {
    disposed = true
    resetLayout()
  }
  session.addEventListener('abort', dispose, { once: true })
  onScopeDispose(() => {
    session.removeEventListener('abort', dispose)
    dispose()
  })
  watch(
    () => props.channelType,
    () => {
      resetLayout()
      void loadPools()
    }
  )

  const syncPoolViews = () => {
    if (disposed || layoutSaving.value || layoutSaveTimer || refreshOrder) return
    const members = groupChannels(props.channels)
    poolViews.value = pools.value.map(pool => ({
      ...pool,
      channels: (members.get(pool.id) ?? []).slice().sort((left, right) => left.priority - right.priority)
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
    if (disposed || layoutSaving.value || loading.value || poolError.value) return false
    if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
    layoutSaveTimer = null
    const revision = generation
    const kind = props.channelType
    const current = () => revision === generation && kind === props.channelType
    layoutSaving.value = true
    let committed = false
    let needsRead = false
    try {
      await channelsApi.saveChannelPoolLayout(kind, poolLayout(poolViews.value))
      committed = true
      if (current()) emit('success', '分组故障转移顺序已保存')
    } catch (error) {
      committed = error instanceof ApiError && !!error.committed
      needsRead = requiresSettingsReload(error) || (error instanceof ApiError && error.status === 409)
      if (current()) {
        const result = committed
          ? '分组布局已写入，但收尾失败'
          : needsRead
            ? '请核对生效的分组布局'
            : '保存分组布局失败'
        emit('error', `${result}：${errorMessage(error)}`)
      }
    }
    if (!current()) return false
    try {
      if (committed || needsRead) await channelStore.refreshChannels(kind)
    } catch (error) {
      if (current()) {
        refreshOrder = true
        poolError.value = `${committed ? '顺序已写入' : '顺序未确认'}，读取失败：${errorMessage(error)}`
      }
    } finally {
      if (current()) {
        layoutSaving.value = false
        syncPoolViews()
      }
    }
    return committed && current()
  }

  // 跨组拖拽会依次更新两组。合并本轮事件，保存中由列表禁用下一次拖拽。
  const scheduleLayoutSave = () => {
    if (disposed || layoutSaving.value || layoutSaveTimer || poolError.value) return
    layoutSaveTimer = setTimeout(() => {
      layoutSaveTimer = null
      void saveLayout()
    }, 0)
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
