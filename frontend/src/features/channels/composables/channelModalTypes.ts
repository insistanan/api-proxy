// 渠道弹窗共享契约：由子 composable 与表单切片共同引用，避免反向依赖编排入口。
import type { Channel, ChannelPayload } from '@/types'
import type { ApiTab } from '@/types/channel'
import type { ChannelDraftPreset } from '@/features/channels/utils/channelDraftPreset'

export interface ChannelModalProps {
  show: boolean
  saving?: boolean
  channel?: Channel | null
  copySource?: Channel | null
  copySourceType?: ApiTab
  channelType: ApiTab
  initialPoolId?: string
  allowProtocolChange?: boolean
  draftPreset?: ChannelDraftPreset | null
}

export interface ChannelModalEmit {
  (event: 'update:show', value: boolean): void
  (event: 'save', channel: ChannelPayload, options?: { isQuickAdd?: boolean }): void
}

export interface ChannelDetailedSections {
  connection: boolean
  identity: boolean
  compatibility: boolean
  advanced: boolean
}

export const DEFAULT_CLOSED_SECTIONS: ChannelDetailedSections = {
  connection: false,
  identity: false,
  compatibility: false,
  advanced: false
}
