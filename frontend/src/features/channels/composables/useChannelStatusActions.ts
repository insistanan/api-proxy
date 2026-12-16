import { ref } from 'vue'
import { ApiError } from '@/shared/services/http'
import { channelApiByType } from '@/features/channels/services/channels'
import type { ApiTab, Channel, ChannelMetrics, ChannelStatus } from '@/types'
import { useChannelStore } from '@/features/channels/stores/channel'

interface ActionEmit {
  (event: 'refresh'): void
  (event: 'error', message: string): void
  (event: 'success', message: string): void
}

export function useChannelStatusActions(
  props: { channelType: ApiTab },
  emit: ActionEmit,
  getChannelMetrics: (index: number) => ChannelMetrics | undefined
) {
  // 共享图片理解渠道可能来自其他协议；所有写操作必须回到渠道自身协议。
  const kindOf = (channel: Channel): ApiTab => channel.kind ?? props.channelType
  const channelStore = useChannelStore()
  const pendingKeepalive = ref(new Set<string>())

  async function toggleKeepalive(channel: Channel) {
    const id = channel.id
    if (!id || pendingKeepalive.value.has(id)) return
    const tab = kindOf(channel)
    const paused = !channel.cacheKeepalivePaused
    pendingKeepalive.value.add(id)
    try {
      try {
        await channelApiByType(tab).updateChannel(channel.index, { cacheKeepalivePaused: paused }, id)
        emit('success', paused ? '已暂停此渠道的缓存保活' : '已恢复缓存保活，等待下一条用户消息')
      } catch (error) {
        if (!(error instanceof ApiError && error.committed)) {
          emit('error', error instanceof Error ? error.message : '切换缓存保活失败')
          return
        }
        emit('error', `${error.message}（保活状态已写入，请勿重复提交）`)
      }
      await channelStore.refreshChannels(tab)
    } catch (error) {
      emit('error', `保活状态已写入，但刷新渠道失败：${error instanceof Error ? error.message : '未知错误'}`)
    } finally {
      pendingKeepalive.value.delete(id)
    }
  }

  const toggleVisionCapability = async (channel: Channel) => {
    const nextValue = !channel.visionCapable

    try {
      await channelApiByType(kindOf(channel)).updateChannel(channel.index, { visionCapable: nextValue }, channel.id)

      emit('refresh')
      emit('success', nextValue ? `已将 ${channel.name} 设为支持图片理解` : `已取消 ${channel.name} 的图片理解支持`)
    } catch (error) {
      if (error instanceof ApiError && error.committed) {
        emit('refresh')
        emit('error', `${error.message}（图片理解能力已写入，请刷新核对，请勿重复提交）`)
        return
      }
      const errorMessage = error instanceof Error ? error.message : '未知错误'
      emit('error', `设置图片理解能力失败: ${errorMessage}`)
    }
  }

  // 设置渠道状态
  const setChannelStatus = async (channel: Channel, status: ChannelStatus, kind: ApiTab = kindOf(channel)) => {
    try {
      if (!channel.id) throw new Error('操作目标缺少稳定渠道 ID，请刷新后重试')
      await channelApiByType(kind).setStatus(channel.index, status, channel.id)
      emit('refresh')
    } catch (error) {
      const errorMessage = error instanceof Error ? error.message : '未知错误'
      if (error instanceof ApiError && error.committed) {
        emit('refresh')
        emit('error', `${errorMessage}（状态已写入，请刷新查看实际状态，请勿重复提交）`)
        return
      }
      emit('error', `设置渠道状态失败: ${errorMessage}`)
    }
  }

  // 恢复暂停渠道与启用备用渠道是同一操作：激活接口统一重置两层熔断，避免恢复到一半的状态。
  const resumeChannel = async (channel: Channel, kind: ApiTab = kindOf(channel)) => {
    await setChannelStatus(channel, 'active', kind)
  }

  const shouldResumeChannel = (channel: Channel): boolean => {
    const status = channel.status || 'active'
    const circuitState = getChannelMetrics(channel.index)?.circuitState
    return status === 'suspended' || (status === 'active' && (circuitState === 'open' || circuitState === 'half_open'))
  }

  const toggleChannelPrimaryStatus = async (channel: Channel) => {
    const currentStatus = channel.status || 'active'
    const kind = kindOf(channel)

    if (shouldResumeChannel(channel)) {
      await resumeChannel(channel, kind)
      return
    }

    if (currentStatus === 'active') {
      await setChannelStatus(channel, 'suspended', kind)
    }
  }

  return {
    kindOf,
    pendingKeepalive,
    toggleKeepalive,
    toggleVisionCapability,
    setChannelStatus,
    resumeChannel,
    shouldResumeChannel,
    toggleChannelPrimaryStatus
  }
}
