<template>
  <div class="space-y-3">
    <div class="flex items-end gap-2">
      <UiSelect
        :model-value="selectedChannelId"
        searchable
        class="flex-1"
        :label="channelLabel"
        :placeholder="channelPlaceholder"
        :items="channelItems"
        item-title="title"
        item-value="value"
        :loading="loading"
        :disabled="disabled || !protocol"
        :no-data-text="noDataText"
        @update:model-value="selectChannel($event ?? null)"
      >
        <template #item="{ item }">
          <span class="min-w-0">
            <span class="block">{{ item.title }}</span>
            <span v-if="item.subtitle" class="block text-xs text-muted-foreground truncate">{{ item.subtitle }}</span>
          </span>
        </template>
      </UiSelect>
      <UiButton
        icon="mdi-refresh"
        variant="text"
        size="small"
        title="刷新可用渠道"
        aria-label="刷新可用渠道"
        :loading="loading"
        :disabled="disabled || !protocol"
        class="mb-1 shrink-0"
        @click="loadChannels"
      />
    </div>

    <p v-if="loadError" role="alert" class="text-xs text-destructive">加载渠道失败：{{ loadError }}</p>

    <div
      v-if="selectedChannel && (selectedChannel.baseUrls.length > 1 || selectedChannel.apiKeys.length > 1)"
      class="grid grid-cols-12 gap-3"
    >
      <UiSelect
        v-if="selectedChannel.baseUrls.length > 1"
        :model-value="selectedBaseUrl"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="上游地址"
        :items="selectedChannel.baseUrls"
        :disabled="disabled"
        @update:model-value="selectBaseUrl($event)"
      />
      <UiSelect
        v-if="selectedChannel.apiKeys.length > 1"
        :model-value="selectedApiKey"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="渠道密钥"
        :items="apiKeyItems"
        item-title="title"
        item-value="value"
        :disabled="disabled"
        @update:model-value="selectApiKey($event)"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, toRef } from 'vue'
import { API_TAB_LABELS, type ConversationProtocol } from '@/features/channels'
import { useDirectChannelPick } from '@/features/clients/composables/useDirectChannelPick'
import { maskApiKey } from '@/shared/utils/format'
import type { DirectChannelSelection } from '@/features/clients/utils/directChannel'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSelect from '@/shared/ui/select/Select.vue'

const props = withDefaults(
  defineProps<{
    protocol: ConversationProtocol | null
    active?: boolean
    resetKey?: string
    disabled?: boolean
  }>(),
  { active: true }
)

const emit = defineEmits<{
  select: [selection: DirectChannelSelection]
}>()

const {
  channels,
  loading,
  loadError,
  selectedChannelId,
  selectedChannel,
  selectedBaseUrl,
  selectedApiKey,
  loadChannels,
  selectChannel,
  selectBaseUrl,
  selectApiKey
} = useDirectChannelPick(toRef(props, 'protocol'), toRef(props, 'active'), toRef(props, 'resetKey'), selection =>
  emit('select', selection)
)

const protocolName = computed(() => (props.protocol ? API_TAB_LABELS[props.protocol] : ''))
const channelLabel = computed(() => (protocolName.value ? `${protocolName.value} 渠道` : '选择渠道'))
const channelPlaceholder = computed(() => {
  if (!props.protocol) return '请先选择模型协议'
  if (loading.value) return '正在加载可用渠道...'
  return `选择可用的 ${protocolName.value} 渠道`
})
const noDataText = computed(() => (props.protocol ? `暂无可用的 ${protocolName.value} 直连渠道` : '请先选择模型协议'))

const channelItems = computed(() =>
  channels.value.map(channel => ({
    title: channel.name,
    value: channel.id,
    subtitle: channel.baseUrls[0] ?? ''
  }))
)

const apiKeyItems = computed(() => {
  const channel = selectedChannel.value
  if (!channel) return []
  return channel.apiKeys.map((key, index) => {
    const name = channel.apiKeyNames[key]?.trim()
    const masked = maskApiKey(key)
    return {
      title: name ? `${name}（${masked}）` : `Key ${index + 1}（${masked}）`,
      value: key
    }
  })
})
</script>
