import { computed, ref, watch, type Ref } from 'vue'
import type { ChannelRecentActivity } from '@/types'
import { chartColor } from '@/shared/theme'
import { formatTokenCount } from '@/shared/utils/format'

/** 波形柱的健康档位，与成功率颜色对应。 */
export type ActivityLevel = 'idle' | 'ok' | 'warn' | 'bad'

export type ActivityBar = {
  x: number
  y: number
  width: number
  height: number
  radius: number
  color: string
  level: ActivityLevel
  gradientKey: string
  latest: boolean
}

function barAppearance(role: 'success' | 'warning' | 'failure', level: ActivityLevel) {
  const color = chartColor(role)
  return { color, level, gradientKey: color.replace(/[^a-zA-Z0-9]+/g, '-') }
}

const idleBar = barAppearance('success', 'idle')
const failedBar = barAppearance('failure', 'bad')
const poorBar = barAppearance('warning', 'bad')
const warningBar = barAppearance('warning', 'warn')
const healthyBar = barAppearance('success', 'ok')

function appearanceFor(requests: number, failures: number) {
  if (!(requests > 0)) return idleBar
  const successRate = ((requests - failures) / requests) * 100
  if (successRate < 20) return failedBar
  if (successRate < 40) return poorBar
  if (successRate < 80) return warningBar
  return healthyBar
}

function peakRequests(segments: ChannelRecentActivity['segments'], minimum: number) {
  return segments.reduce((peak, segment) => Math.max(peak, segment.requestCount), minimum)
}

export function useChannelActivity(recentActivity: Ref<ChannelRecentActivity[]>) {
  // 活跃度数据 Map 缓存（避免线性查找）
  const activityMap = computed(() => {
    const map = new Map<number, ChannelRecentActivity>()
    for (const a of recentActivity.value) {
      map.set(a.channelIndex, a)
    }
    return map
  })

  // 每个渠道的历史最大请求数（用于固定柱状图高度比例）
  const maxRequestsHistory = ref(new Map<number, number>())

  // 更新历史最大值（只在当前最大值更大时更新，保持历史峰值）
  watch(
    activityMap,
    newMap => {
      for (const channelIndex of maxRequestsHistory.value.keys()) {
        if (!newMap.has(channelIndex)) maxRequestsHistory.value.delete(channelIndex)
      }
      for (const [channelIndex, activity] of newMap.entries()) {
        if (!activity.segments || activity.segments.length === 0) continue

        const currentMax = peakRequests(activity.segments, 0)
        const historicalMax = maxRequestsHistory.value.get(channelIndex) ?? 0

        if (currentMax > historicalMax) {
          maxRequestsHistory.value.set(channelIndex, currentMax)
        }
      }
    },
    { immediate: true }
  )

  // 获取渠道的活跃度数据
  const getChannelActivity = (channelIndex: number): ChannelRecentActivity | undefined => {
    return activityMap.value.get(channelIndex)
  }

  // 缓存所有渠道的柱状图数据（避免在模板中重复计算）
  const activityBarsCache = computed<Map<number, ActivityBar[]>>(previous => {
    const cache = new Map<number, ActivityBar[]>()
    const storeBars = (channelIndex: number, bars: ActivityBar[]) => {
      const oldBars = previous?.get(channelIndex)
      const unchanged =
        oldBars &&
        oldBars.length === bars.length &&
        bars.every((bar, index) => {
          const old = oldBars[index]
          return (
            bar.x === old.x &&
            bar.y === old.y &&
            bar.width === old.width &&
            bar.height === old.height &&
            bar.radius === old.radius &&
            bar.color === old.color &&
            bar.level === old.level &&
            bar.gradientKey === old.gradientKey &&
            bar.latest === old.latest
          )
        })
      // 保留未变化的派生数组，让波形组件跳过与自身无关的指标刷新。
      cache.set(channelIndex, oldBars && unchanged ? oldBars : bars)
    }

    for (const [channelIndex, activity] of activityMap.value.entries()) {
      if (!activity.segments?.length) {
        storeBars(channelIndex, [])
        continue
      }

      const segments = activity.segments
      const numSegments = segments.length
      const barWidth = 150 / numSegments
      const barGap = barWidth * 0.2
      const actualBarWidth = barWidth - barGap

      // 使用历史最大值作为归一化基准（避免高流量段离开后柱子突然变高）
      const maxRequests = maxRequestsHistory.value.get(channelIndex) ?? peakRequests(segments, 1)

      const bars: ActivityBar[] = []

      for (let i = 0; i < numSegments; i++) {
        const segment = segments[i]
        const requests = segment.requestCount
        // 空段仍通过原始下标保留时间位置，但不生成不可见的 SVG 节点。
        if (requests === 0) continue

        const height = Math.max((requests / maxRequests) * 85, requests > 0 ? 2 : 0)

        bars.push({
          ...appearanceFor(requests, segment.failureCount),
          x: i * barWidth + barGap / 2,
          y: 100 - height,
          width: actualBarWidth,
          height,
          radius: Math.min(actualBarWidth / 2, 1.5),
          latest: i === numSegments - 1
        })
      }

      storeBars(channelIndex, bars)
    }

    return cache
  })

  // 生成波形柱状图数据（从缓存中读取）
  const getActivityBars = (channelIndex: number): ActivityBar[] => {
    return activityBarsCache.value.get(channelIndex) ?? []
  }

  // 格式化 RPM 显示
  const formatRPM = (channelIndex: number): string => {
    const activity = getChannelActivity(channelIndex)
    if (!activity || activity.rpm === 0) return '--'
    if (activity.rpm >= 10) return activity.rpm.toFixed(0)
    return activity.rpm.toFixed(1)
  }

  // 格式化 TPM 显示
  const formatTPM = (channelIndex: number): string => {
    const activity = getChannelActivity(channelIndex)
    if (!activity || activity.tpm === 0) return '--'
    return formatTokenCount(activity.tpm)
  }

  // 判断渠道是否有活跃度数据
  const hasActivityData = (channelIndex: number): boolean => {
    const activity = getChannelActivity(channelIndex)
    if (!activity) return false
    return activity.rpm > 0 || activity.tpm > 0
  }

  return {
    getChannelActivity,
    getActivityBars,
    formatRPM,
    formatTPM,
    hasActivityData
  }
}
