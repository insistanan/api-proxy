import { defineStore } from 'pinia'
import { ref, shallowRef, computed, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ApiError } from '@/shared/services/http'
import { API_TABS } from '@/features/channels/services/channel-api'
import { channelApiByType, channelsApi } from '@/features/channels/services/channels'
import { LATENCY_VALID_DURATION } from '@/features/channels/utils/channelMetricsFormat'
import type {
  ApiTab,
  Channel,
  ChannelsResponse,
  ChannelMetrics,
  ChannelRecentActivity,
  ChannelDashboardResponse,
  VisionChannel
} from '@/types'
import type { ChannelPool } from '@/types/channel'

// Dashboard 是只读响应快照，整体替换；不为大量统计段创建深层响应式代理。
interface DashboardCache {
  metrics: ChannelMetrics[]
  recentActivity: ChannelDashboardResponse['recentActivity'] | undefined
  otherPoolActivity?: ChannelDashboardResponse['otherPoolActivity']
}

const perTab = <T>(create: () => T) => Object.fromEntries(API_TABS.map(tab => [tab, create()])) as Record<ApiTab, T>
const emptyChannels = (): ChannelsResponse => ({ channels: [], current: -1, loadBalance: 'failover' })
const emptyDashboard = (): DashboardCache => ({ metrics: [], recentActivity: undefined })

const ACTIVE_REFRESH_INTERVAL = 2000
const IDLE_REFRESH_INTERVAL = 6000 // 与后端活跃度分段间隔一致

// 合并渠道数据，保留本地的延迟测试结果
function mergeChannelsWithLocalData(newChannels: Channel[], existingChannels: Channel[] | undefined): Channel[] {
  if (!existingChannels) return newChannels

  const now = Date.now()
  const existingByID = new Map(existingChannels.filter(channel => channel.id).map(channel => [channel.id, channel]))
  const mergedChannels = newChannels.map(newCh => {
    const existingCh = newCh.id ? existingByID.get(newCh.id) : undefined
    let merged = newCh
    // 只有在 5 分钟有效期内才保留本地延迟测试结果
    if (existingCh?.latencyTestTime && now - existingCh.latencyTestTime < LATENCY_VALID_DURATION) {
      merged = {
        ...newCh,
        latency: existingCh.latency,
        latencyTestTime: existingCh.latencyTestTime
      }
    }
    // 渠道是 JSON 配置；内容未变时复用对象，避免统计刷新触发全部渠道表单和菜单更新。
    return existingCh && JSON.stringify(merged) === JSON.stringify(existingCh) ? existingCh : merged
  })
  return mergedChannels.length === existingChannels.length &&
    mergedChannels.every((channel, index) => channel === existingChannels[index])
    ? existingChannels
    : mergedChannels
}

// 刷新按发起协议排队；每次调用仅接收自己协议的结果，某项失败不阻断后续刷新。
// 先判过期再出队，避免注销后的迟到任务删掉新排入的同协议刷新。
function createRefreshQueue() {
  let loop: Promise<void> | null = null
  const queued = new Map<ApiTab, Promise<void>>()

  function enqueue(tab: ApiTab, isStale: () => boolean, run: () => Promise<void>) {
    const existing = queued.get(tab)
    if (existing) return existing
    const task = async () => {
      if (isStale()) return
      queued.delete(tab)
      await run()
    }
    // 前项成功或失败都继续排队，但失败仍由前项自己的调用方接收。
    const request = (loop ?? Promise.resolve()).then(task, task)
    const completion = request.finally(() => {
      if (loop === completion) loop = null
    })
    queued.set(tab, completion)
    loop = completion
    return completion
  }

  function clear() {
    queued.clear()
    loop = null
  }

  return { enqueue, clear }
}

// 保存渠道（添加或更新）；isStale 为真表示认证会话已结束。
async function saveChannelWith(
  ca: ReturnType<typeof channelApiByType>,
  channel: Omit<Channel, 'id' | 'index' | 'latency'>,
  editingChannelIndex: number | null,
  options: { isQuickAdd?: boolean; expectedChannelId?: string } | undefined,
  isStale: () => boolean
): Promise<{ message: string; quickAddMessage?: string; warning?: string }> {
  if (editingChannelIndex !== null) {
    if (!options?.expectedChannelId) throw new Error('编辑目标缺少稳定渠道 ID，请重新打开编辑器')
    await ca.updateChannel(editingChannelIndex, channel, options.expectedChannelId)
    return { message: '渠道更新成功' }
  }

  const created = await ca.addChannel(channel)
  if (isStale()) throw new DOMException('认证会话已结束', 'AbortError')
  const result = { message: '渠道添加成功' }
  if (!options?.isQuickAdd) return result

  // 创建与促销是两个提交点，后一步失败不能让用户重复创建渠道。
  try {
    await ca.setPromotion(created.channel.index, 300, 0, created.channel.id)
    return {
      ...result,
      quickAddMessage: `渠道 ${channel.name} 已设置促销（5分钟内优先使用，仍受健康检查与熔断限制）`
    }
  } catch (err) {
    const message = err instanceof Error ? err.message : '未知错误'
    const detail = err instanceof ApiError && err.committed ? '促销已保存，但后续处理失败' : '促销设置失败'
    return { ...result, warning: `${detail}: ${message}。渠道已创建，请勿重复添加` }
  }
}

// 延迟测试：结果按稳定渠道 ID 写回，测试期间列表刷新不会写错对象；lifetime 变化后丢弃结果。
function createChannelPing(
  channelsDataMap: { value: Record<ApiTab, ChannelsResponse> },
  activeTab: { value: ApiTab },
  currentLifetime: () => number
) {
  const isPingingAll = ref(false)

  async function pingChannel(channelId: number, tab: ApiTab = activeTab.value) {
    const generation = currentLifetime()
    const targetId = channelsDataMap.value[tab].channels.find(c => c.index === channelId)?.id
    const result = await channelApiByType(tab).pingChannel(channelId)
    if (generation !== currentLifetime()) return { success: false }

    const channel =
      targetId === undefined ? undefined : channelsDataMap.value[tab].channels.find(c => c.id === targetId)
    if (channel) {
      channel.latency = result.latency
      channel.latencyTestTime = Date.now()
    }

    return { success: true, latency: result.latency }
  }

  async function pingAllChannels() {
    if (isPingingAll.value) return { success: false, message: '正在测试中' }
    const generation = currentLifetime()

    const tab = activeTab.value
    const targets = new Map(channelsDataMap.value[tab].channels.map(c => [c.index, c.id]))
    isPingingAll.value = true
    try {
      const results = await channelApiByType(tab).pingAllChannels()
      if (generation !== currentLifetime()) return { success: false }

      const currentByID = new Map<string, Channel>()
      for (const channel of channelsDataMap.value[tab].channels) {
        if (channel.id !== undefined && !currentByID.has(channel.id)) currentByID.set(channel.id, channel)
      }
      const now = Date.now()
      for (const result of results) {
        const targetId = targets.get(result.id)
        const channel = targetId === undefined ? undefined : currentByID.get(targetId)
        if (channel) {
          channel.latency = result.latency
          channel.latencyTestTime = now
        }
      }

      return { success: true }
    } finally {
      if (generation === currentLifetime()) isPingingAll.value = false
    }
  }

  return { isPingingAll, pingChannel, pingAllChannels }
}

// 存在活跃会话或最新分段有请求时视为活跃。
function isDashboardActive(snapshot: DashboardCache) {
  const latestBucketHasRequests = (item: ChannelRecentActivity) =>
    (item.segments[item.segments.length - 1]?.requestCount ?? 0) > 0
  return (
    snapshot.metrics.some(item => (item.activeConversations ?? 0) > 0 || (item.activeKeepaliveSessions ?? 0) > 0) ||
    snapshot.recentActivity?.some(latestBucketHasRequests) ||
    Object.values(snapshot.otherPoolActivity ?? {}).some(latestBucketHasRequests)
  )
}

// 自动刷新定时器（串行 setTimeout，避免重入）；页面隐藏时暂停刷新并按空闲间隔轮询。
function createAutoRefresh(refresh: () => Promise<unknown>, isActive: () => boolean | undefined) {
  let timer: ReturnType<typeof setTimeout> | null = null
  let generation = 0
  const visible = () => typeof document === 'undefined' || !document.hidden

  function stop() {
    generation++
    if (!timer) return
    clearTimeout(timer)
    timer = null
  }

  function start() {
    stop()
    const current = generation
    const schedule = (delay: number) => {
      timer = setTimeout(() => {
        void tick()
      }, delay)
    }
    const tick = async () => {
      if (current !== generation) return
      try {
        // 看板隐藏到托盘或浏览器后台时暂停刷新，代理和危险命令通知仍独立运行。
        if (visible()) await refresh()
      } catch (error) {
        console.warn('自动刷新失败:', error)
      } finally {
        if (current === generation) schedule(visible() && isActive() ? ACTIVE_REFRESH_INTERVAL : IDLE_REFRESH_INTERVAL)
      }
    }
    schedule(ACTIVE_REFRESH_INTERVAL)
  }

  return { start, stop }
}

// 汇总当前协议和其他池中参与常规对话外的渠道活跃度，按稳定渠道 ID 索引。
function buildPoolActivityByID(snapshot: DashboardCache, channels: Channel[]): Map<string, ChannelRecentActivity> {
  const activity = new Map<string, ChannelRecentActivity>(Object.entries(snapshot.otherPoolActivity ?? {}))
  const local = new Map((snapshot.recentActivity ?? []).map(a => [a.channelIndex, a]))
  for (const channel of channels) {
    const a = local.get(channel.index)
    if (channel.id && channel.excludeFromConversation && a && a.rpm > 0) activity.set(channel.id, a)
  }
  return activity
}

// 管理渠道分组与公用图片理解池的缓存和请求代次，避免切换协议后的迟到响应覆盖新数据。
function createPoolAndVisionState(activeTab: { value: ApiTab }) {
  // 分组卡片与渠道抽屉共享配置；按协议隔离，避免切换后的迟到响应覆盖当前分组。
  const channelPoolsMap = shallowRef(perTab(() => [] as ChannelPool[]))
  const poolRevisions = perTab(() => 0)
  // 四个会话协议共享的公用图片理解池，渠道自带所属协议。
  const visionChannels = ref<VisionChannel[]>([])
  let visionRevision = 0

  async function refreshChannelPools(tab: ApiTab = activeTab.value) {
    const revision = ++poolRevisions[tab]
    const response = await channelsApi.getChannelPools(tab)
    if (!Array.isArray(response.pools)) throw new Error('渠道分组响应格式无效')
    if (poolRevisions[tab] === revision) {
      channelPoolsMap.value = { ...channelPoolsMap.value, [tab]: response.pools }
    }
  }

  /** 刷新跨协议共享的公用图片理解池。 */
  async function refreshVisionChannels() {
    const revision = ++visionRevision
    const response = await channelsApi.getVisionChannels()
    if (!Array.isArray(response.channels)) throw new Error('图片理解池响应格式无效')
    if (revision === visionRevision) visionChannels.value = response.channels
  }

  function clear() {
    visionRevision++
    channelPoolsMap.value = perTab(() => [] as ChannelPool[])
    visionChannels.value = []
    for (const tab of API_TABS) poolRevisions[tab]++
  }

  return { channelPoolsMap, visionChannels, refreshChannelPools, refreshVisionChannels, clear }
}

// 应用刷新得到的渠道和 Dashboard 快照：保留本地有效延迟缓存，且仅在内容变化时替换渠道数组。
function applyDashboardSnapshot(
  tab: ApiTab,
  dashboard: ChannelDashboardResponse,
  channelsDataMap: { value: Record<ApiTab, ChannelsResponse> },
  dashboardCache: { value: Record<ApiTab, DashboardCache> }
) {
  const previous = channelsDataMap.value[tab]
  const channels = mergeChannelsWithLocalData(dashboard.channels, previous.channels)
  if (channels !== previous.channels || dashboard.loadBalance !== previous.loadBalance) {
    channelsDataMap.value[tab] = {
      channels,
      current: previous.current, // 保留当前选中状态
      loadBalance: dashboard.loadBalance
    }
  }
  // shallowRef 必须替换根对象；其余协议继续复用各自快照。
  dashboardCache.value = {
    ...dashboardCache.value,
    [tab]: {
      metrics: dashboard.metrics,
      recentActivity: dashboard.recentActivity,
      otherPoolActivity: dashboard.otherPoolActivity
    }
  }
}

function countActiveChannels(channels: Channel[]) {
  return channels.filter(
    ch => !ch.excludeFromConversation && (ch.status === 'active' || ch.status === undefined || ch.status === '')
  ).length
}

function countFailoverChannels(channels: Channel[]) {
  return channels.filter(
    ch =>
      !ch.excludeFromConversation && ch.status !== 'disabled' && ch.status !== 'deprecated' && ch.status !== 'deleted'
  ).length
}

/**
 * 渠道数据管理 Store
 *
 * 职责：
 * - 管理各 API 类型的渠道数据
 * - 管理渠道指标和统计数据
 * - 提供渠道操作方法（添加、编辑、删除、测试延迟等）
 * - 管理自动刷新定时器
 */
export const useChannelStore = defineStore('channel', () => {
  // ===== 状态 =====

  // 当前协议跟随路由参数；非法参数回落到 Messages。
  const router = useRouter()
  const activeTab = ref<ApiTab>('messages')
  watch(
    () => router.currentRoute.value.params.type,
    type => {
      activeTab.value = API_TABS.find(tab => tab === type) ?? 'messages'
    },
    { immediate: true }
  )

  // 各协议的渠道配置与 Dashboard 快照分别缓存，切换协议时不闪烁。
  const channelsDataMap = ref(perTab(emptyChannels))
  const dashboardCache = shallowRef(perTab(emptyDashboard))
  const poolsState = createPoolAndVisionState(activeTab)
  const { channelPoolsMap, visionChannels, refreshChannelPools, refreshVisionChannels } = poolsState
  const locateRequest = shallowRef<{ protocol: ApiTab; id: string } | null>(null)

  const isSavingChannel = ref(false)
  const isDeletingChannel = ref(false)

  // 最近一次刷新是否成功；null 表示尚未完成首次刷新。
  const refreshState = ref(perTab(() => ({ loaded: false, error: '' })))
  const currentRefresh = computed(() => refreshState.value[activeTab.value])
  const lastRefreshSuccess = computed(() => (currentRefresh.value.error ? false : currentRefresh.value.loaded || null))

  let lifetime = 0
  const refreshQueue = createRefreshQueue()
  const { isPingingAll, pingChannel, pingAllChannels } = createChannelPing(channelsDataMap, activeTab, () => lifetime)

  // ===== 计算属性 =====

  // 根据当前 Tab 返回对应的渠道数据
  const currentChannelsData = computed(() => channelsDataMap.value[activeTab.value])

  // 各类型对应的统一 API 方法集（收敛：store 内不再散落各协议命名方法）
  const tabApi = (tab: ApiTab = activeTab.value) => channelApiByType(tab)

  // 根据当前 Tab 返回对应的 Dashboard 数据（独立缓存，避免切换闪烁）
  const currentDashboardMetrics = computed(() => dashboardCache.value[activeTab.value].metrics)
  const currentDashboardRecentActivity = computed(() => dashboardCache.value[activeTab.value].recentActivity)
  const poolActivityByID = computed(() =>
    buildPoolActivityByID(dashboardCache.value[activeTab.value], currentChannelsData.value.channels)
  )

  // 活跃渠道数（仅 active 状态）
  const activeChannelCount = computed(() => countActiveChannels(currentChannelsData.value.channels))

  // 参与故障转移的渠道数（active + suspended）
  const failoverChannelCount = computed(() => countFailoverChannels(currentChannelsData.value.channels))

  // ===== 操作方法 =====

  /**
   * 刷新渠道数据
   */
  async function refreshChannels(tab: ApiTab = activeTab.value) {
    const generation = lifetime
    return refreshQueue.enqueue(
      tab,
      () => generation !== lifetime,
      async () => {
        try {
          const dashboard = await channelsApi.getChannelDashboard(tab)
          if (generation !== lifetime) return
          applyDashboardSnapshot(tab, dashboard, channelsDataMap, dashboardCache)
          refreshState.value[tab] = { loaded: true, error: '' }
        } catch (error) {
          if (generation === lifetime)
            refreshState.value[tab].error = error instanceof Error ? error.message : String(error)
          throw error
        }
      }
    )
  }

  /**
   * 保存渠道（添加或更新）
   */
  async function saveChannel(
    channel: Omit<Channel, 'id' | 'index' | 'latency'>,
    editingChannelIndex: number | null,
    options?: { isQuickAdd?: boolean; expectedChannelId?: string },
    tab: ApiTab = activeTab.value
  ): Promise<{ message: string; quickAddMessage?: string; warning?: string }> {
    const generation = lifetime
    return saveChannelWith(tabApi(tab), channel, editingChannelIndex, options, () => generation !== lifetime)
  }

  /**
   * 删除渠道
   */
  async function deleteChannel(channelId: number, expectedId: string, tab: ApiTab = activeTab.value) {
    await tabApi(tab).deleteChannel(channelId, expectedId)
    return { success: true, message: '渠道删除成功' }
  }

  const { start: startAutoRefresh, stop: stopAutoRefresh } = createAutoRefresh(
    () => refreshChannels(),
    () => isDashboardActive(dashboardCache.value[activeTab.value])
  )

  /**
   * 清空所有渠道数据（用于注销）
   */
  function clearChannels() {
    stopAutoRefresh()
    lifetime++
    refreshQueue.clear()
    channelsDataMap.value = perTab(emptyChannels)
    dashboardCache.value = perTab(emptyDashboard)
    poolsState.clear()
    locateRequest.value = null
    refreshState.value = perTab(() => ({ loaded: false, error: '' }))
    isPingingAll.value = false
    isSavingChannel.value = false
    isDeletingChannel.value = false
  }

  // ===== 返回公开接口 =====
  return {
    // 状态
    activeTab,
    channelsDataMap,
    channelPoolsMap,
    visionChannels,
    locateRequest,
    isPingingAll,
    isSavingChannel,
    isDeletingChannel,
    currentRefresh,
    lastRefreshSuccess,

    // 计算属性
    currentChannelsData,
    currentDashboardMetrics,
    currentDashboardRecentActivity,
    poolActivityByID,
    activeChannelCount,
    failoverChannelCount,

    // 方法
    refreshChannels,
    refreshChannelPools,
    refreshVisionChannels,
    saveChannel,
    deleteChannel,
    pingChannel,
    pingAllChannels,
    startAutoRefresh,
    stopAutoRefresh,
    clearChannels
  }
})
