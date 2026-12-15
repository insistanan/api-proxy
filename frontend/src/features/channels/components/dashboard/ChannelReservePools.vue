<template>
  <div>
    <DisclosureSection
      v-for="pool in pools"
      :key="pool.status"
      v-model="expanded[pool.status]"
      :title="pool.title"
      :description="pool.description"
      :icon="pool.icon"
      :count="pool.channels.length"
      lazy
    >
      <div
        v-if="pool.channels.length"
        class="inactive-pool"
        :class="{ 'deprecated-pool': pool.status === 'deprecated' }"
      >
        <div
          v-for="channel in pool.channels"
          :id="channel.id ? channelAnchorId(channelType, channel.id) : undefined"
          :key="channel.id ?? channel.index"
          class="inactive-channel-row"
          tabindex="-1"
        >
          <!-- 渠道信息 -->
          <div class="channel-info">
            <div class="channel-info-main">
              <span
                class="font-medium channel-name-link"
                tabindex="0"
                role="button"
                @click="$emit('edit', channel)"
                @keydown.enter="$emit('edit', channel)"
                @keydown.space.prevent="$emit('edit', channel)"
                >{{ channel.name }}</span
              >
              <ChannelWebsiteLink :channel="channel" />
              <span class="text-xs text-muted-foreground/65 ml-2">{{
                channelServiceLabel(channelType, channel.serviceType)
              }}</span>
              <UiBadge v-if="channel.temporary" size="x-small" color="warning" variant="tonal" class="ml-2">
                临时 {{ formatDateTimeOr(channel.temporaryUntil) }}
              </UiBadge>
              <UiTooltip
                v-if="isConversationProtocol(channelType) && pool.status === 'disabled' && channel.visionCapable"
                text="支持图片理解"
                location="top"
                :open-delay="150"
              >
                <template #activator>
                  <UiBadge size="x-small" color="primary" variant="flat" class="ml-2 vision-default-chip">
                    <UiIcon start size="12">mdi-image-search-outline</UiIcon>
                    图片
                  </UiBadge>
                </template>
              </UiTooltip>
            </div>
            <div class="channel-info-meta">
              <ChannelMappingBlock
                :channel="channel"
                :channel-type="channelType"
                :preview-limit="26"
                @edit="$emit('edit', channel)"
              />
            </div>
            <div v-if="pool.status === 'deprecated'" class="channel-info-desc text-xs text-muted-foreground/65">
              弃用时间：{{ formatDateTimeOr(channel.deprecatedAt) }}
            </div>
            <div v-else-if="channel.description" class="channel-info-desc text-xs text-muted-foreground/65">
              {{ channel.description }}
            </div>
          </div>

          <!-- API密钥数量 -->
          <div class="channel-keys">
            <UiBadge size="x-small" variant="outlined" color="grey" class="keys-chip" @click="$emit('edit', channel)">
              <UiIcon start size="x-small">mdi-key</UiIcon>
              {{ channel.apiKeys?.length || 0 }}
            </UiBadge>
          </div>

          <!-- 操作按钮 -->
          <div class="channel-actions">
            <template v-if="pool.status === 'disabled'">
              <UiButton size="small" color="success" variant="tonal" @click="emit('enable', channel)">
                <UiIcon start size="small">mdi-play-circle</UiIcon>
                启用
              </UiButton>

              <UiMenu>
                <template #activator>
                  <UiButton icon size="x-small" variant="text" :aria-label="`打开 ${channel.name} 的备用渠道菜单`">
                    <UiIcon size="small">mdi-dots-vertical</UiIcon>
                  </UiButton>
                </template>
                <UiList>
                  <ChannelActionItem icon="mdi-pencil" label="编辑" @click="$emit('edit', channel)" />
                  <ChannelActionItem icon="mdi-content-copy" label="复制渠道" @click="emit('duplicate', channel)" />
                  <ChannelActionItem
                    v-if="isConversationProtocol(channelType)"
                    :icon="channel.visionCapable ? 'mdi-check-circle' : 'mdi-image-search-outline'"
                    :icon-color="channel.visionCapable ? 'success' : 'primary'"
                    :label="channel.visionCapable ? '取消支持图片理解' : '设为支持图片理解'"
                    @click="emit('vision', channel)"
                  />
                  <hr class="border-0 border-t border-border" />
                  <ChannelActionItem
                    icon="mdi-play-circle"
                    icon-color="success"
                    label="启用"
                    @click="emit('enable', channel)"
                  />
                  <ChannelActionItem
                    icon="mdi-archive-clock-outline"
                    icon-color="grey"
                    label="移至弃用池"
                    @click="emit('status', channel, 'deprecated')"
                  />
                  <ChannelActionItem
                    icon="mdi-delete"
                    icon-color="error"
                    label="删除"
                    @click="$emit('delete', channel.index)"
                  />
                </UiList>
              </UiMenu>
            </template>
            <template v-else>
              <UiButton size="small" color="grey" variant="tonal" @click="emit('status', channel, 'disabled')">
                <UiIcon start size="small">mdi-archive-outline</UiIcon>
                转备用
              </UiButton>
              <UiButton size="small" color="error" variant="text" @click="$emit('delete', channel.index)">
                <UiIcon start size="small">mdi-delete</UiIcon>
                删除
              </UiButton>
            </template>
          </div>
        </div>
      </div>

      <div v-else-if="pool.status === 'disabled'" class="text-center py-4 text-muted-foreground text-xs">
        所有渠道都处于活跃状态
      </div>
      <EmptyState
        v-else
        variant="inline"
        icon="mdi-archive-outline"
        title="暂无弃用渠道"
        description="停用或删除渠道时会先移入这里，可随时恢复。"
      />
    </DisclosureSection>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiList from '@/shared/ui/navigation/List.vue'
import ChannelActionItem from '@/features/channels/components/dashboard/ChannelActionItem.vue'
import UiMenu from '@/shared/ui/overlay/Menu.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
// 备用与弃用资源池只负责展示和发出操作事件，配置写入由父级编排。
import type { Channel, ChannelStatus } from '@/types'
import { computed, nextTick, reactive, watch } from 'vue'
import { channelAnchorId } from '@/features/channels/utils/channelSearch'
import { isConversationProtocol, type ApiTab } from '@/features/channels/services/channel-api'
import { channelServiceLabel } from '@/features/channels/utils/imagesChannelProtocol'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import ChannelMappingBlock from '@/features/channels/components/dashboard/ChannelMappingBlock.vue'
import ChannelWebsiteLink from '@/features/channels/components/dashboard/ChannelWebsiteLink.vue'
import DisclosureSection from '@/shared/components/layout/DisclosureSection.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'

const props = defineProps<{
  inactiveChannels: Channel[]
  deprecatedChannels: Channel[]
  channelType: ApiTab
}>()

const expanded = reactive({ disabled: false, deprecated: false })
const pools = computed(
  () =>
    [
      {
        status: 'disabled',
        channels: props.inactiveChannels,
        title: '备用渠道',
        description: '暂不参与调度，启用后回到所属分组。',
        icon: 'mdi-archive-outline'
      },
      {
        status: 'deprecated',
        channels: props.deprecatedChannels,
        title: '弃用渠道',
        description: '可转为备用或手动删除；弃用超过 3 天后由后台清理。',
        icon: 'mdi-archive-clock-outline'
      }
    ] as const
)
watch(
  () => props.channelType,
  () => {
    expanded.disabled = expanded.deprecated = false
  }
)

async function revealChannel(channel: Channel) {
  if (channel.excludeFromConversation) return
  if (channel.status === 'disabled' || channel.status === 'deprecated') expanded[channel.status] = true
  await nextTick()
}

defineExpose({ revealChannel })

const emit = defineEmits<{
  edit: [channel: Channel]
  delete: [index: number]
  enable: [channel: Channel]
  duplicate: [channel: Channel]
  vision: [channel: Channel]
  status: [channel: Channel, status: ChannelStatus]
}>()
</script>

<style scoped src="@/features/channels/styles/channel-orchestration.css"></style>
