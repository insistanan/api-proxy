<template>
  <UiMenu :max-width="280">
    <template #activator>
      <UiButton
        ref="trigger"
        icon
        size="x-small"
        variant="text"
        title="打开快捷菜单"
        :aria-label="`打开 ${channel.name} 的快捷菜单`"
      >
        <UiIcon size="small">mdi-dots-vertical</UiIcon>
      </UiButton>
    </template>

    <UiList class="channel-quick-menu w-56 max-w-full">
      <div
        class="truncate border-b border-border px-3 py-2 text-xs font-semibold text-foreground"
        :title="channel.name"
      >
        {{ channel.name }}
      </div>
      <template v-for="(section, index) in sections" :key="section.title">
        <hr v-if="index" class="my-1 border-0 border-t border-border" />
        <div class="px-3 pb-0.5 text-[11px] font-medium text-muted-foreground" :class="index ? 'pt-1' : 'pt-1.5'">
          {{ section.title }}
        </div>
        <ChannelActionItem
          v-for="action in section.actions"
          :key="action.id"
          :label="action.label"
          :icon="action.icon"
          :icon-color="action.iconColor"
          :disabled="action.disabled"
          :color="action.id === 'delete' ? 'error' : undefined"
          :emphasized="action.id === 'delete'"
          @click="activate(action.id)"
        />
      </template>
    </UiList>
  </UiMenu>
</template>

<script lang="ts">
export const channelMenuActions = [
  'edit',
  'duplicate',
  'toggleVision',
  'copyConfig',
  'quickTest',
  'ping',
  'logs',
  'promotion',
  'resume',
  'suspend',
  'disable',
  'deprecate'
] as const
export type ChannelMenuAction = (typeof channelMenuActions)[number]
</script>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiList from '@/shared/ui/navigation/List.vue'
import ChannelActionItem from '@/features/channels/components/dashboard/ChannelActionItem.vue'
import { computed, ref } from 'vue'
import UiMenu from '@/shared/ui/overlay/Menu.vue'
import type { Channel } from '@/types'

const props = withDefaults(
  defineProps<{
    channel: Channel
    position?: number
    total?: number
    copied?: boolean
    allowReorder?: boolean
    allowVision?: boolean
  }>(),
  {
    position: 0,
    total: 1,
    copied: false,
    allowReorder: true,
    allowVision: true
  }
)

// 通用操作统一走 action；排序和删除单独发出事件。
const emit = defineEmits<{
  action: [action: ChannelMenuAction]
  move: []
  moveTop: []
  moveBottom: []
  delete: []
}>()

type Item = {
  id: ChannelMenuAction | 'move' | 'moveTop' | 'moveBottom' | 'delete'
  icon: string
  label: string
  iconColor?: string
  disabled?: boolean
}

const sections = computed<{ title: string; actions: Item[] }[]>(() => [
  {
    title: '常用与诊断',
    actions: [
      { id: 'edit', icon: 'mdi-pencil', label: '编辑渠道' },
      { id: 'quickTest', icon: 'mdi-test-tube', label: '快捷测试' },
      { id: 'ping', icon: 'mdi-speedometer', label: '测试延迟' },
      { id: 'logs', icon: 'mdi-text-box-search-outline', label: '请求日志' }
    ]
  },
  {
    title: '配置与排序',
    actions: [
      { id: 'duplicate', icon: 'mdi-content-copy', label: '克隆渠道' },
      props.copied
        ? { id: 'copyConfig', icon: 'mdi-check', iconColor: 'success', label: '已复制配置' }
        : { id: 'copyConfig', icon: 'mdi-code-json', label: '复制连接信息（含密钥）' },
      ...(props.allowVision
        ? ([
            props.channel.visionCapable
              ? { id: 'toggleVision', icon: 'mdi-check-circle', iconColor: 'success', label: '取消图片理解' }
              : { id: 'toggleVision', icon: 'mdi-image-search-outline', label: '设为图片理解' }
          ] satisfies Item[])
        : []),
      {
        id: 'promotion',
        icon: 'mdi-rocket-launch',
        label: '限时抢优先',
        disabled: props.position === 0 && props.total <= 1
      },
      ...(props.allowReorder
        ? ([
            { id: 'move', icon: 'mdi-swap-horizontal', label: '移动到分组或位置' },
            { id: 'moveTop', icon: 'mdi-arrow-collapse-up', label: '置顶', disabled: props.position <= 0 },
            {
              id: 'moveBottom',
              icon: 'mdi-arrow-collapse-down',
              label: '置底',
              disabled: props.position >= props.total - 1
            }
          ] satisfies Item[])
        : [])
    ]
  },
  {
    title: '状态与危险操作',
    actions: [
      props.channel.status === 'suspended'
        ? { id: 'resume', icon: 'mdi-play-circle', iconColor: 'success', label: '恢复（重置指标）' }
        : { id: 'suspend', icon: 'mdi-pause-circle', iconColor: 'warning', label: '暂停调度' },
      { id: 'disable', icon: 'mdi-stop-circle', label: '禁用（移至备用池）' },
      { id: 'deprecate', icon: 'mdi-archive-clock-outline', label: '弃用（移至弃用池）' },
      { id: 'delete', icon: 'mdi-delete', iconColor: 'error', label: '删除渠道' }
    ]
  }
])

const trigger = ref<{ $el: HTMLElement }>()
function activate(action: Item['id']) {
  const button = trigger.value?.$el
  if (button) button.focus({ preventScroll: true })
  if (action === 'move') emit('move')
  else if (action === 'moveTop') emit('moveTop')
  else if (action === 'moveBottom') emit('moveBottom')
  else if (action === 'delete') emit('delete')
  else emit('action', action)
}
</script>

<style scoped>
@reference "@/styles/index.css";

.channel-quick-menu {
  @apply space-y-0.5;
}
.channel-quick-menu :deep(.ui-list-item) {
  @apply min-h-9 gap-3 px-3 py-2 transition-colors;
}
</style>
