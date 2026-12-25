<template>
  <section v-if="isConversationProtocol(channelType)" class="vision-pool-section">
    <header class="vision-pool-header">
      <div class="flex items-center gap-2">
        <UiIcon size="small" color="primary">mdi-image-search-outline</UiIcon>
        <span class="text-sm font-medium">公用纯图片理解池</span>
        <UiBadge size="x-small">{{ visionChannels.length }}</UiBadge>
      </div>
      <div class="flex items-center gap-2">
        <span class="section-inline-label">会话入口共享 · 仅用于图片理解</span>
        <UiButton
          icon="mdi-plus"
          size="x-small"
          color="primary"
          variant="tonal"
          title="添加图片理解渠道"
          aria-label="添加图片理解渠道"
          @click="emit('addPresetChannel', 'vision')"
        />
      </div>
    </header>
    <div class="vision-channel-list">
      <div
        v-for="channel in visionChannels"
        :id="channel.id ? channelAnchorId(channel.kind ?? channelType, channel.id) : undefined"
        :key="channel.id"
        class="vision-channel-row"
        tabindex="-1"
        @click="emit('edit', channel)"
      >
        <UiIcon size="small" color="primary">mdi-image-search-outline</UiIcon>
        <ChannelStatusBadge :status="channel.status" />
        <UiButton
          v-if="channel.status === 'suspended'"
          size="x-small"
          color="success"
          variant="tonal"
          prepend-icon="mdi-play-circle"
          :title="`恢复 ${channel.name} 为活跃`"
          :aria-label="`将 ${channel.name} 恢复为活跃`"
          @click.stop="emit('toggleVisionStatus', channel)"
        >
          恢复
        </UiButton>
        <button type="button" class="font-medium truncate" :title="channel.name" @click.stop="emit('edit', channel)">
          {{ channel.name }}
        </button>
        <ChannelWebsiteLink :channel="channel" />
        <UiBadge v-if="channel.kind && channel.kind !== channelType" size="x-small" variant="text">
          {{ protocolLabel(channel.kind) }}
        </UiBadge>
        <span class="text-xs text-muted-foreground">{{
          channelServiceLabel(channel.kind ?? channelType, channel.serviceType)
        }}</span>
        <PoolChannelActivity :activity="channel.id ? channelStore.poolActivityByID.get(channel.id) : undefined" />
        <UiBadge size="x-small" variant="outlined">
          <UiIcon size="x-small">mdi-key</UiIcon>{{ channel.apiKeys?.length || 0 }}
        </UiBadge>
        <div class="vision-channel-actions" @click.stop>
          <slot name="vision-actions" :channel="channel" />
          <UiButton
            icon
            size="x-small"
            color="error"
            variant="text"
            title="删除渠道"
            @click="emit('delete', channel.index, channel.kind)"
          >
            <UiIcon size="small">mdi-delete</UiIcon>
          </UiButton>
        </div>
      </div>
      <EmptyState
        v-if="visionChannels.length === 0"
        variant="inline"
        icon="mdi-image-multiple-outline"
        title="暂无公用图片理解渠道"
        description="点击右上角 + 新建，或在渠道的编排设置中把它加入公用池。"
      />
    </div>
  </section>

  <section v-if="excludedChannels.length" class="vision-pool-section">
    <header class="vision-pool-header"><span class="text-sm font-medium">未参与调度的渠道</span></header>
    <div class="vision-channel-list">
      <div
        v-for="channel in excludedChannels"
        :id="channel.id ? channelAnchorId(channelType, channel.id) : undefined"
        :key="channel.index"
        class="vision-channel-row"
        tabindex="-1"
      >
        <ChannelStatusBadge :status="channel.status" />
        <button type="button" class="font-medium truncate" :title="channel.name" @click.stop="emit('edit', channel)">
          {{ channel.name }}
        </button>
        <UiButton size="x-small" variant="text" @click="emit('edit', channel)">配置</UiButton>
        <UiButton size="x-small" color="error" variant="text" @click="emit('delete', channel.index, channelType)"
          >删除</UiButton
        >
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ChannelStatusBadge from '@/features/channels/components/dashboard/ChannelStatusBadge.vue'
import ChannelWebsiteLink from '@/features/channels/components/dashboard/ChannelWebsiteLink.vue'
import PoolChannelActivity from '@/features/channels/components/dashboard/PoolChannelActivity.vue'
import { channelServiceLabel } from '@/features/channels/utils/imagesChannelProtocol'
import { API_TAB_LABELS, isConversationProtocol, type ApiTab } from '@/types/channel'
import { useChannelStore } from '@/features/channels/stores/channel'
import { channelAnchorId } from '@/features/channels/utils/channelSearch'
import type { Channel } from '@/types'

defineProps<{
  channelType: ApiTab
  visionChannels: Channel[]
  excludedChannels: Channel[]
}>()
const emit = defineEmits<{
  addPresetChannel: [preset: 'vision']
  edit: [channel: Channel]
  delete: [channelId: number, kind?: ApiTab]
  toggleVisionStatus: [channel: Channel]
}>()
const channelStore = useChannelStore()
const protocolLabel = (kind: ApiTab) => API_TAB_LABELS[kind]
</script>

<style scoped src="@/features/channels/styles/channel-auxiliary-pools.css"></style>
