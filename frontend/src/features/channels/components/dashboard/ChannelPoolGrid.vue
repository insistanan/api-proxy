<template>
  <SearchLibrary v-if="channelType === 'embeddings'" catalog-only class="mb-4" />
  <section class="pool-section">
    <header class="section-header">
      <div class="section-heading-mark">
        <UiIcon size="20" color="primary">mdi-swap-horizontal</UiIcon>
        <div class="text-sm font-medium font-bold">渠道分组</div>
        <UiBadge size="x-small" color="primary" variant="tonal">{{ pools.length }}</UiBadge>
        <slot name="heading" />
      </div>
      <div class="pool-filter-bar">
        <UiInput
          ref="searchInput"
          v-model="channelQuery"
          aria-label="搜索分组内渠道"
          placeholder="名称、地址或模型（/）"
          prepend-inner-icon="mdi-magnify"
          density="compact"
          hide-details
          clearable
          class="pool-search-input"
        />
        <UiToggleGroup v-model="statusFilter" aria-label="渠道状态筛选" class="pool-status-filter">
          <UiButton value="all" size="x-small">全部</UiButton>
          <UiButton value="active" size="x-small">活跃</UiButton>
          <UiButton value="suspended" size="x-small">暂停</UiButton>
        </UiToggleGroup>
        <UiButton v-if="isFiltering" size="small" variant="text" @click="resetFilters">重置筛选</UiButton>
      </div>
      <div class="pool-header-actions">
        <UiToggleGroup v-model="viewMode" aria-label="渠道视图">
          <UiButton value="layout" size="x-small">编排</UiButton>
          <UiButton value="compare" size="x-small">紧凑比较</UiButton>
        </UiToggleGroup>
        <UiButton size="small" variant="outlined" :disabled="!collapsiblePools.length" @click="toggleAllPools">
          {{ allPoolsCollapsed ? '展开全部' : '收起全部' }}
        </UiButton>
        <UiButton
          size="small"
          color="primary"
          variant="tonal"
          prepend-icon="mdi-plus"
          @click="dialogs?.openCreateDialog()"
        >
          新建分组
        </UiButton>
      </div>
    </header>

    <p v-if="isFiltering || comparing" class="mb-2 text-xs text-muted-foreground">
      顺序按实际调度优先级显示。请在未筛选的编排视图中移动渠道。
    </p>
    <div v-if="poolError" role="alert" class="mb-3 flex flex-wrap items-center gap-2 text-sm text-destructive">
      {{ poolError }}<UiButton size="small" :loading="loading" @click="loadPools">重新读取</UiButton>
    </div>
    <UiProgress v-if="loading" indeterminate color="primary" class="mb-3" />
    <EmptyState
      v-if="!loading && !poolError && isFiltering && visiblePoolViews.length === 0"
      variant="inline"
      icon="mdi-magnify-close"
      title="没有匹配的渠道"
      description="试试清空关键词或切换状态筛选。"
      class="panel-surface py-8"
    >
      <UiButton size="small" variant="outlined" @click="resetFilters">重置筛选</UiButton>
    </EmptyState>
    <div v-else class="pool-grid" :class="{ 'is-single': comparing || visiblePoolViews.length <= 1 }">
      <div v-for="(column, columnIndex) in poolColumns" :key="columnIndex" class="pool-column">
        <section
          v-for="{ pool, order } in column"
          :id="pool.id === FREE_POOL_ID ? freeChannelAnchor : undefined"
          :key="pool.id"
          :tabindex="pool.id === FREE_POOL_ID ? -1 : undefined"
          class="pool-card panel-surface"
          :class="{ 'is-default': pool.id === 'default', 'is-collapsed': collapsedPools.has(pool.id) }"
          :style="{ order }"
        >
          <FreeChannelPool v-if="pool.id === FREE_POOL_ID">
            <template #summary>
              <slot v-for="channel in pool.channels" :key="channel.id" name="free-summary" :channel="channel" />
            </template>
            <template #activity>
              <slot v-for="channel in pool.channels" :key="channel.id" name="free-activity" :channel="channel" />
            </template>
          </FreeChannelPool>
          <template v-else>
            <header class="pool-card-header">
              <button
                type="button"
                class="pool-card-toggle"
                :aria-expanded="!collapsedPools.has(pool.id)"
                :aria-controls="`pool-${channelType}-${pool.id}`"
                @click="togglePool(pool.id)"
              >
                <UiIcon size="18">{{ collapsedPools.has(pool.id) ? 'mdi-chevron-right' : 'mdi-chevron-down' }}</UiIcon>
                <span class="pool-identity">
                  <span class="pool-name" :title="pool.name">{{ pool.name }}</span>
                  <span class="pool-rule" :title="pool.id === 'default' ? undefined : pool.modelMatcher">
                    <template v-if="pool.id === 'default'">未匹配或命中分组不可用时使用</template>
                    <template v-else>匹配：{{ pool.modelMatcher }}</template>
                  </span>
                </span>
              </button>
              <div class="flex items-center gap-1">
                <span class="pool-channel-count">{{ pool.channels.length }} 个渠道</span>
                <UiButton
                  icon="mdi-plus"
                  size="x-small"
                  variant="text"
                  :title="`添加渠道到 ${pool.name}`"
                  :aria-label="`添加渠道到 ${pool.name}`"
                  @click="emit('addChannel', pool.id)"
                />
                <UiButton
                  v-if="pool.id !== 'default'"
                  icon
                  size="x-small"
                  variant="text"
                  title="编辑分组"
                  :aria-label="`编辑分组 ${pool.name}`"
                  @click="dialogs?.openEditDialog(pool)"
                >
                  <UiIcon size="small">mdi-pencil</UiIcon>
                </UiButton>
                <UiButton
                  v-if="pool.id !== 'default'"
                  icon
                  size="x-small"
                  color="error"
                  variant="text"
                  title="删除分组"
                  :aria-label="`删除分组 ${pool.name}`"
                  @click="dialogs?.openDeletePoolDialog(pool)"
                >
                  <UiIcon size="small">mdi-delete</UiIcon>
                </UiButton>
              </div>
            </header>
            <div :id="`pool-${channelType}-${pool.id}`">
              <VueDraggable
                v-if="!collapsedPools.has(pool.id)"
                :model-value="pool.channels"
                :clone="keepChannel"
                handle=".drag-handle"
                :disabled="!canArrange"
                :group="{ name: `channel-pools-${channelType}`, pull: true, put: true }"
                :animation="dragDuration"
                :scroll="true"
                :scroll-sensitivity="90"
                :scroll-speed="18"
                :empty-insert-threshold="48"
                ghost-class="pool-ghost"
                chosen-class="pool-chosen"
                drag-class="pool-dragging"
                class="pool-channel-list"
                :force-fallback="true"
                :fallback-on-body="true"
                @update:model-value="applyPoolOrder(pool, $event)"
              >
                <div
                  v-for="(element, index) in pool.channels"
                  :id="element.id ? channelAnchorId(channelType, element.id) : undefined"
                  :key="element.id"
                  class="pool-drag-item"
                  tabindex="-1"
                >
                  <slot
                    name="channel"
                    :channel="element"
                    :index="channelPosition(element, index)"
                    :comparing="comparing"
                    :can-arrange="canArrange && !!element.id"
                    :open-move="() => openMove(pool, element)"
                    :pool="pool"
                    :move_to_top="() => moveWithinPool(pool, index, 0)"
                    :move_to_bottom="() => moveWithinPool(pool, index, pool.channels.length - 1)"
                  >
                    <div class="pool-channel-row" @click="emit('edit', element)">
                      <span class="drag-handle"><UiIcon size="small">mdi-drag-vertical</UiIcon></span>
                      <span class="pool-index">{{ index + 1 }}</span>
                      <ChannelStatusBadge :status="element.status" />
                      <div class="pool-channel-main">
                        <span class="font-medium">{{ element.name }}</span>
                        <span class="text-xs text-muted-foreground">{{
                          channelServiceLabel(props.channelType, element.serviceType)
                        }}</span>
                      </div>
                    </div>
                  </slot>
                </div>
              </VueDraggable>
              <EmptyState
                v-if="!collapsedPools.has(pool.id) && pool.channels.length === 0"
                variant="inline"
                icon="mdi-tray-arrow-down"
                title="分组内暂无渠道"
                description="可从其他分组移入"
              >
                <UiButton size="small" variant="tonal" @click="emit('addChannel', pool.id)"
                  >添加到 {{ pool.name }}</UiButton
                >
              </EmptyState>
            </div>
          </template>
        </section>
      </div>
    </div>
  </section>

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
        <UiBadge v-if="channel.kind && channel.kind !== props.channelType" size="x-small" variant="text">
          {{ protocolLabel(channel.kind) }}
        </UiBadge>
        <span class="text-xs text-muted-foreground">{{
          channelServiceLabel(channel.kind ?? props.channelType, channel.serviceType)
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

  <ChannelPoolDialogs
    ref="dialogs"
    :channel-type="channelType"
    :load-pools="loadPools"
    @error="emit('error', $event)"
    @success="emit('success', $event)"
    @refresh="emit('refresh')"
  />
  <AppDialog
    v-model="moveOpen"
    size="sm"
    :title="`移动 ${moving?.name ?? '渠道'}`"
    :busy="layoutSaving"
    :confirm="{ text: '保存调度顺序', disabled: !moveAllowed }"
    @confirm="confirmMove"
  >
    <div class="grid gap-4">
      <UiSelect v-model="destination" label="目标分组" :items="destinations" @update:model-value="beforeId = ''" />
      <UiSelect v-model="beforeId" label="插入位置" :items="positions" />
      <p v-if="!sourcePool || !targetPool" role="alert">渠道或目标分组不可用，请关闭后重新选择。</p>
    </div>
  </AppDialog>
</template>

<script setup lang="ts">
import { acceptsPageShortcut } from '@/shared/ui/overlay/context'
import SearchLibrary from '@/shared/components/ai/SearchLibrary.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import type { Channel, VisionChannel } from '@/types'
import ChannelStatusBadge from '@/features/channels/components/dashboard/ChannelStatusBadge.vue'
import PoolChannelActivity from '@/features/channels/components/dashboard/PoolChannelActivity.vue'
import ChannelWebsiteLink from '@/features/channels/components/dashboard/ChannelWebsiteLink.vue'
import { channelServiceLabel } from '@/features/channels/utils/imagesChannelProtocol'
import { API_TAB_LABELS, isConversationProtocol, type ApiTab } from '@/features/channels/services/channel-api'
import { useChannelStore } from '@/features/channels/stores/channel'
import { FREE_POOL_ID } from '@/features/channels/services/free-channels'
import { channelAnchorId } from '@/features/channels/utils/channelSearch'
import type { ChannelDraftPreset } from '@/features/channels/utils/channelDraftPreset'
import FreeChannelPool from '@/features/channels/components/dashboard/FreeChannelPool.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ChannelPoolDialogs from '@/features/channels/components/dashboard/ChannelPoolDialogs.vue'
import { useChannelPoolDisplay, type PoolView } from '@/features/channels/composables/useChannelPoolDisplay'
import { useChannelPoolLayout } from '@/features/channels/composables/useChannelPoolLayout'

const props = defineProps<{
  channels: Channel[]
  channelType: ApiTab
  // 四个会话协议共享的公用纯图片理解池；渠道自带所属协议。
  sharedVisionChannels?: VisionChannel[]
}>()
const emit = defineEmits<{
  addChannel: [poolId: string]
  addPresetChannel: [preset: ChannelDraftPreset]
  edit: [channel: Channel]
  delete: [channelId: number, kind?: ApiTab]
  error: [message: string]
  success: [message: string]
  refresh: []
  toggleVisionStatus: [channel: Channel]
}>()

const channelStore = useChannelStore()
const {
  pools,
  poolViews,
  loading,
  layoutSaving,
  poolError,
  loadPools,
  waitForLoad,
  saveLayout,
  scheduleLayoutSave,
  moveChannel
} = useChannelPoolLayout(props, emit)
const freeChannelAnchor = computed(() => {
  const id = props.channels.find(channel => channel.builtinProvider)?.id
  return id ? channelAnchorId(props.channelType, id) : undefined
})
const dragDuration =
  typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 0 : 150
const dialogs = ref<InstanceType<typeof ChannelPoolDialogs>>()
const searchInput = ref<{ $el?: HTMLElement }>()
const {
  channelQuery,
  statusFilter,
  resetFilters,
  isFiltering,
  viewMode,
  comparing,
  priorities,
  collapsedPools,
  collapsiblePools,
  allPoolsCollapsed,
  toggleAllPools,
  togglePool,
  visiblePoolViews,
  poolColumns
} = useChannelPoolDisplay(poolViews)
function channelPosition(channel: Channel, visibleIndex: number) {
  // 筛选仅取 poolViews 的子集，成员在原始优先级表中必然存在。
  return isFiltering.value ? priorities.value.get(channel.id)! : visibleIndex
}
const canArrange = computed(
  () => !isFiltering.value && !comparing.value && !layoutSaving.value && !loading.value && !poolError.value
)
const moveOpen = ref(false)
const moving = ref<Channel>()
const destination = ref('')
const beforeId = ref('')
const destinations = computed(() => collapsiblePools.value.map(pool => ({ title: pool.name, value: pool.id })))
const targetPool = computed(() => collapsiblePools.value.find(pool => pool.id === destination.value))
const sourcePool = computed(() =>
  collapsiblePools.value.find(pool => pool.channels.some(item => item.id === moving.value?.id))
)
const positions = computed(() => [
  ...(targetPool.value?.channels ?? [])
    .filter(item => item.id && item.id !== moving.value?.id)
    .map(item => ({ title: `在 ${item.name} 之前`, value: item.id! })),
  { title: '分组末尾', value: '' }
])
const moveAllowed = computed(() => {
  if (!canArrange.value || !moving.value?.id || !sourcePool.value || !targetPool.value) return false
  if (!positions.value.some(position => position.value === beforeId.value)) return false
  const items = sourcePool.value.channels
  const index = items.findIndex(item => item.id === moving.value?.id)
  return sourcePool.value !== targetPool.value || (items[index + 1]?.id ?? '') !== beforeId.value
})

function openMove(pool: PoolView, channel: Channel) {
  moving.value = channel
  destination.value = pool.id
  beforeId.value = ''
  moveOpen.value = true
}
async function confirmMove() {
  const source = sourcePool.value
  const target = targetPool.value
  if (!moveAllowed.value || !source || !target) return
  const kind = props.channelType
  moveChannel(
    source,
    source.channels.findIndex(item => item.id === moving.value?.id),
    target,
    beforeId.value
  )
  if ((await saveLayout()) && kind === props.channelType) {
    moveOpen.value = false
    collapsedPools.value.delete(target.id)
  }
}

async function revealChannel(channel: Channel) {
  resetFilters()
  await waitForLoad()
  const collapsed = new Set(collapsedPools.value)
  collapsed.delete(channel.poolId)
  collapsedPools.value = collapsed
  await nextTick()
}

defineExpose({ revealChannel })

const focusSearchOnSlash = (event: KeyboardEvent) => {
  if (event.key !== '/' || event.ctrlKey || event.metaKey || event.altKey) return
  if (!acceptsPageShortcut(event)) return
  event.preventDefault()
  searchInput.value?.$el?.querySelector<HTMLInputElement>('input')?.focus()
}

onMounted(() => {
  void loadPools()
  window.addEventListener('keydown', focusSearchOnSlash)
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', focusSearchOnSlash)
})
watch(() => props.channelType, resetFilters)

const visionChannels = computed(() => {
  const source =
    props.sharedVisionChannels ??
    props.channels.filter(channel => channel.excludeFromConversation && channel.visionCapable)
  return source.filter(channel => channel.status !== 'deleted')
})
const excludedChannels = computed(() =>
  props.channels.filter(
    channel => channel.excludeFromConversation && !channel.visionCapable && channel.status !== 'deleted'
  )
)
const protocolLabel = (kind?: ApiTab) => (kind ? API_TAB_LABELS[kind] : '')

const keepChannel = (channel: Channel) => channel
function applyPoolOrder(pool: PoolView, channels: Channel[]) {
  if (!canArrange.value) return
  pool.channels = channels
  scheduleLayoutSave()
}

const moveWithinPool = (pool: PoolView, from: number, to: number) => {
  if (!canArrange.value || from === to) return
  const before = from < to ? pool.channels[to + 1]?.id : pool.channels[to]?.id
  moveChannel(pool, from, pool, before ?? '')
  scheduleLayoutSave()
}
</script>

<style scoped src="@/features/channels/styles/channel-pool-grid.css"></style>
