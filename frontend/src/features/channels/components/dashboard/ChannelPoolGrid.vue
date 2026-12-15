<template>
  <SearchLibrary v-if="channelType === 'embeddings'" catalog-only class="mb-4" />
  <section class="pool-section">
    <header class="section-header">
      <div class="section-heading-mark">
        <UiIcon size="20" color="primary">mdi-swap-horizontal</UiIcon>
        <div class="text-sm font-medium font-bold">渠道分组</div>
        <UiBadge size="x-small" color="primary" variant="tonal">{{ pools.length }}</UiBadge>
        <slot name="heading"></slot>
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
        <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="openCreateDialog">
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
              <slot
                v-for="channel in pool.channels"
                :key="channel.id || channel.index"
                name="free-summary"
                :channel="channel"
              ></slot>
            </template>
            <template #activity>
              <slot
                v-for="channel in pool.channels"
                :key="channel.id || channel.index"
                name="free-activity"
                :channel="channel"
              ></slot>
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
                  @click="openEditDialog(pool)"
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
                  @click="openDeletePoolDialog(pool)"
                >
                  <UiIcon size="small">mdi-delete</UiIcon>
                </UiButton>
              </div>
            </header>
            <div :id="`pool-${channelType}-${pool.id}`">
              <draggable
                v-if="!collapsedPools.has(pool.id)"
                :list="pool.channels"
                item-key="id"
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
                @change="scheduleLayoutSave"
              >
                <template #item="{ element, index }">
                  <div
                    :id="element.id ? channelAnchorId(channelType, element.id) : undefined"
                    class="pool-drag-item"
                    tabindex="-1"
                  >
                    <slot
                      name="channel"
                      :channel="element"
                      :index="isFiltering ? priorities.get(element.id) : index"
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
                        <ChannelStatusBadge :status="element.status || 'active'" />
                        <div class="pool-channel-main">
                          <span class="font-medium">{{ element.name }}</span>
                          <span class="text-xs text-muted-foreground">{{
                            channelServiceLabel(props.channelType, element.serviceType)
                          }}</span>
                        </div>
                      </div>
                    </slot>
                  </div>
                </template>
              </draggable>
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
        :key="`${channel.kind ?? channelType}-${channel.id ?? channel.index}`"
        class="vision-channel-row"
        tabindex="-1"
        @click="emit('edit', channel)"
      >
        <UiIcon size="small" color="primary">mdi-image-search-outline</UiIcon>
        <ChannelStatusBadge :status="channel.status || 'active'" />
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
          <UiIcon start size="x-small">mdi-key</UiIcon>{{ channel.apiKeys?.length || 0 }}
        </UiBadge>
        <div class="vision-channel-actions" @click.stop>
          <slot name="vision-actions" :channel="channel"></slot>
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
        <ChannelStatusBadge :status="channel.status || 'active'" />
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

  <AppDialog
    v-model="poolDialog"
    :busy="saving"
    :title="editingPool ? '编辑分组' : '新建分组'"
    size="sm"
    :cancel-action="requestClosePool"
    :confirm="{ text: '保存', loading: saving, disabled: !poolName.trim() || !normalizedPoolMatcher }"
    @confirm="savePool"
  >
    <UiInput v-model="poolName" label="名称" density="compact" autofocus />
    <UiSelect
      v-model="poolMatcher"
      searchable
      creatable
      label="模型名称包含"
      :items="matcherOptions"
      @keyup.enter="savePool"
    />
  </AppDialog>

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

  <DraftGuard :dirty="poolDialog && poolDirty" :busy="saving" />
  <ConfirmDialog v-bind="discardDialog" />
  <ConfirmDialog
    v-model="deletePoolDialog"
    title="删除分组"
    :message="deletePoolMessage"
    confirm-text="删除"
    :loading="saving"
    @confirm="deletePool"
  />
</template>

<script setup lang="ts">
import { acceptsPageShortcut } from '@/shared/ui/overlay/context'
import { runWithBusy } from '@/shared/composables/runWithBusy'

import SearchLibrary from '@/shared/components/ai/SearchLibrary.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import draggable from 'vuedraggable'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { ApiError } from '@/shared/services/http'
import type { Channel, ChannelPool, ChannelDeletionImpact, VisionChannel } from '@/types'
import { channelsApi } from '@/features/channels/services/channels'
import { deletionImpactWarning } from '@/features/channels/utils/deletionImpact'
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
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useConfirm } from '@/shared/composables/useConfirm'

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
const pools = computed(() => channelStore.channelPoolsMap[props.channelType])
const freeChannelAnchor = computed(() => {
  const id = props.channels.find(channel => channel.builtinProvider)?.id
  return id ? channelAnchorId(props.channelType, id) : undefined
})
const dragDuration =
  typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 0 : 150
const loading = ref(false)
const saving = ref(false)
const layoutSaving = ref(false)
const poolDialog = ref(false)
const deletePoolDialog = ref(false)
const editingPool = ref<ChannelPool | null>(null)
const deletingPool = ref<ChannelPool | null>(null)
const deletingPoolKind = ref<ApiTab>(props.channelType)
const deletingPoolImpact = ref<ChannelDeletionImpact | null>(null)
const preparingDelete = ref(false)
const poolName = ref('')
const poolMatcher = ref<string | null>('')
const { askConfirm, dialog: discardDialog } = useConfirm()
const poolDirty = computed(
  () =>
    poolName.value !== (editingPool.value?.name ?? '') ||
    (poolMatcher.value ?? '') !== (editingPool.value?.modelMatcher ?? '')
)

function requestClosePool() {
  if (!poolDirty.value) {
    poolDialog.value = false
    return
  }
  askConfirm({
    message: '分组修改尚未保存，放弃修改并关闭吗？',
    confirmText: '放弃修改',
    action: () => {
      poolDialog.value = false
    }
  })
}

type PoolView = ChannelPool & { channels: Channel[] }
const poolViews = ref<PoolView[]>([])
const channelQuery = ref<string | null>('')
const statusFilter = ref<'all' | 'active' | 'suspended'>('all')
const searchInput = ref<{ $el?: HTMLElement }>()
const isFiltering = computed(() => Boolean((channelQuery.value ?? '').trim()) || statusFilter.value !== 'all')
const viewMode = ref<'layout' | 'compare'>('layout')
const comparing = computed(() => viewMode.value === 'compare')
const canArrange = computed(
  () => !isFiltering.value && !comparing.value && !layoutSaving.value && !loading.value && !poolError.value
)
const priorities = computed(
  () => new Map(poolViews.value.flatMap(pool => pool.channels.map((item, index) => [item.id, index] as const)))
)
const collapsedPools = ref(new Set<string>())
const collapsiblePools = computed(() => poolViews.value.filter(pool => pool.id !== FREE_POOL_ID))
const allPoolsCollapsed = computed(
  () => collapsiblePools.value.length > 0 && collapsiblePools.value.every(pool => collapsedPools.value.has(pool.id))
)
const toggleAllPools = () => {
  collapsedPools.value = allPoolsCollapsed.value ? new Set() : new Set(collapsiblePools.value.map(pool => pool.id))
}
const togglePool = (id: string) => {
  const collapsed = new Set(collapsedPools.value)
  if (collapsed.has(id)) collapsed.delete(id)
  else collapsed.add(id)
  collapsedPools.value = collapsed
}
let layoutSaveTimer: ReturnType<typeof setTimeout> | null = null
let layoutRevision = 0
let submittedLayoutRevision = 0
let disposed = false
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

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))
const normalizedPoolMatcher = computed(() => String(poolMatcher.value ?? '').trim())

function resetFilters() {
  channelQuery.value = ''
  statusFilter.value = 'all'
}

const poolError = ref('')
const refreshOrder = ref(false)
const poolReads = useLatestLoad(loading)
let poolLoad: Promise<void> | undefined
const loadPools = () =>
  (poolLoad = poolReads.run(
    async () => {
      const kind = props.channelType
      if (refreshOrder.value) await channelStore.refreshChannels(kind)
      await channelStore.refreshChannelPools(kind)
    },
    () => {
      poolError.value = ''
      refreshOrder.value = false
      if (layoutRevision !== submittedLayoutRevision) scheduleLayoutSave()
    },
    error => {
      poolError.value = `加载渠道分组失败：${errorMessage(error)}`
    }
  ))

async function revealChannel(channel: Channel) {
  resetFilters()
  await poolLoad
  const collapsed = new Set(collapsedPools.value)
  collapsed.delete(channel.poolId || 'default')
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
  disposed = true
  if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
  window.removeEventListener('keydown', focusSearchOnSlash)
})
watch(
  () => props.channelType,
  () => {
    if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
    layoutSaveTimer = null
    submittedLayoutRevision = ++layoutRevision
    poolError.value = ''
    refreshOrder.value = false
    deletePoolDialog.value = false
    channelQuery.value = ''
    statusFilter.value = 'all'
    void loadPools()
  }
)

const isActiveOrSuspended = (channel: Channel) => ['active', 'suspended'].includes(channel.status || 'active')

const syncPoolViews = () => {
  if (layoutSaving.value || layoutSaveTimer || layoutRevision !== submittedLayoutRevision) return
  const members = new Map<string, Channel[]>()
  for (const channel of props.channels) {
    if (channel.excludeFromConversation || !isActiveOrSuspended(channel)) continue
    const poolId = channel.poolId || 'default'
    const group = members.get(poolId)
    if (group) group.push(channel)
    else members.set(poolId, [channel])
  }
  poolViews.value = pools.value.map(pool => ({
    ...pool,
    channels: (members.get(pool.id) ?? [])
      .slice()
      .sort((left, right) => (left.priority || left.index + 1) - (right.priority || right.index + 1))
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

const matchesChannelFilter = (channel: Channel) => {
  const status = channel.status || 'active'
  if (statusFilter.value !== 'all' && status !== statusFilter.value) return false
  const keyword = (channelQuery.value ?? '').trim().toLowerCase()
  if (!keyword) return true
  const haystack = [
    channel.name,
    channel.baseUrl,
    ...(channel.baseUrls ?? []),
    channel.serviceType,
    channel.description,
    ...Object.keys(channel.modelMapping ?? {}),
    ...Object.values(channel.modelMapping ?? {})
  ]
    .filter(Boolean)
    .join(' ')
    .toLowerCase()
  return haystack.includes(keyword)
}

const visiblePoolViews = computed(() => {
  if (!isFiltering.value) return poolViews.value
  return poolViews.value
    .map(pool => ({
      ...pool,
      channels: pool.id === FREE_POOL_ID ? pool.channels : pool.channels.filter(matchesChannelFilter)
    }))
    .filter(pool => {
      if (pool.id === FREE_POOL_ID) {
        if (statusFilter.value !== 'all') return false
        const keyword = (channelQuery.value ?? '').trim().toLowerCase()
        return !keyword || '免费分组 kilo free'.includes(keyword)
      }
      return pool.channels.length > 0
    })
})

const poolColumns = computed(() => {
  const items = visiblePoolViews.value
  if (comparing.value || items.length <= 1) {
    return [items.map((pool, order) => ({ pool, order }))]
  }
  const left: Array<{ pool: PoolView; order: number }> = []
  const right: Array<{ pool: PoolView; order: number }> = []
  let leftWeight = 0
  let rightWeight = 0
  items.forEach((pool, order) => {
    const weight =
      pool.id === FREE_POOL_ID ? 2.2 : collapsedPools.value.has(pool.id) ? 1.4 : 2 + Math.max(1, pool.channels.length)
    if (leftWeight <= rightWeight) {
      left.push({ pool, order })
      leftWeight += weight
    } else {
      right.push({ pool, order })
      rightWeight += weight
    }
  })
  return [left, right]
})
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
const deletePoolMessage = computed(() => {
  const impact = deletingPoolImpact.value
  if (!impact) return ''
  return `确定删除分组“${impact.name}”吗？该分组下的全部 ${impact.channelCount} 个渠道也将一并删除（含暂停、备用、弃用及图片理解渠道），此操作不可撤销。${deletionImpactWarning(impact)}`
})

const matcherOptions = computed(() => {
  if (props.channelType === 'messages') return ['claude']
  if (props.channelType === 'responses') return ['gpt']
  if (props.channelType === 'gemini') return ['gemini']
  return []
})

const saveLayout = async () => {
  if (layoutSaving.value) return false
  if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
  layoutSaveTimer = null
  const revision = layoutRevision
  submittedLayoutRevision = revision
  const kind = props.channelType
  layoutSaving.value = true
  let committed = false
  try {
    const layout = poolViews.value.map(pool => ({
      poolId: pool.id,
      channelIds: pool.channels.map(channel => {
        if (!channel.id) throw new Error(`渠道 ${channel.name} 缺少稳定 ID`)
        return channel.id
      })
    }))
    await channelsApi.saveChannelPoolLayout(kind, layout)
    committed = true
    emit('success', '分组故障转移顺序已保存')
  } catch (error) {
    committed = error instanceof ApiError && !!error.committed
    emit(
      'error',
      committed
        ? `${errorMessage(error)}（布局已写入，请刷新核对，请勿重复提交）`
        : `保存分组布局失败：${errorMessage(error)}`
    )
  }
  try {
    if (committed) await channelStore.refreshChannels(kind)
  } catch (error) {
    if (kind === props.channelType) {
      refreshOrder.value = true
      poolError.value = `顺序已写入，读取失败：${errorMessage(error)}`
    }
  } finally {
    layoutSaving.value = false
    if (kind === props.channelType && revision !== layoutRevision) {
      if (!poolError.value) scheduleLayoutSave()
    } else if (!committed || !poolError.value) syncPoolViews()
  }
  return committed
}

const scheduleLayoutSave = () => {
  if (disposed) return
  layoutRevision++
  if (layoutSaveTimer) clearTimeout(layoutSaveTimer)
  layoutSaveTimer = setTimeout(() => {
    layoutSaveTimer = null
    if (!layoutSaving.value) void saveLayout()
  }, 0)
}

const moveChannel = (source: PoolView, from: number, target: PoolView, before: string) => {
  const [channel] = source.channels.splice(from, 1)
  const to = before ? target.channels.findIndex(item => item.id === before) : target.channels.length
  target.channels.splice(to, 0, channel)
}

const moveWithinPool = (pool: PoolView, from: number, to: number) => {
  if (!canArrange.value || from === to) return
  const before = from < to ? pool.channels[to + 1]?.id : pool.channels[to]?.id
  moveChannel(pool, from, pool, before ?? '')
  scheduleLayoutSave()
}

const openCreateDialog = () => {
  editingPool.value = null
  poolName.value = ''
  poolMatcher.value = ''
  poolDialog.value = true
}

const openEditDialog = (pool: ChannelPool) => {
  if (pool.id === 'default') return
  editingPool.value = pool
  poolName.value = pool.name
  poolMatcher.value = pool.modelMatcher
  poolDialog.value = true
}

const savePool = async () => {
  if (saving.value) return
  const name = poolName.value.trim()
  const modelMatcher = normalizedPoolMatcher.value
  if (!name || !modelMatcher) return
  return runWithBusy(
    saving,
    async () => {
      if (editingPool.value) {
        await channelsApi.updateChannelPool(props.channelType, editingPool.value.id, { name, modelMatcher })
        emit('success', '分组配置已更新')
      } else {
        await channelsApi.createChannelPool(props.channelType, { name, modelMatcher })
        emit('success', '分组已创建')
      }
      poolDialog.value = false
      await loadPools()
    },
    async error => {
      if (error instanceof ApiError && error.committed) {
        poolDialog.value = false
        emit('error', `${errorMessage(error)}（分组已写入，请刷新核对，请勿重复创建）`)
        await loadPools()
        return
      }
      emit('error', `保存分组失败：${errorMessage(error)}`)
    }
  )
}

const openDeletePoolDialog = async (pool: ChannelPool) => {
  if (preparingDelete.value || saving.value || deletePoolDialog.value) return
  const kind = props.channelType
  return runWithBusy(
    preparingDelete,
    async () => {
      const impact = await channelsApi.getChannelPoolDeletionImpact(kind, pool.id)
      if (kind !== props.channelType) return
      deletingPool.value = pool
      deletingPoolKind.value = kind
      deletingPoolImpact.value = impact
      deletePoolDialog.value = true
    },
    error => {
      emit('error', `读取分组删除影响失败：${errorMessage(error)}`)
    }
  )
}

const deletePool = async () => {
  const pool = deletingPool.value
  if (!pool || saving.value) return
  return runWithBusy(
    saving,
    async () => {
      await channelsApi.deleteChannelPool(deletingPoolKind.value, pool.id)
      deletePoolDialog.value = false
      emit('success', '分组及其渠道已删除')
      emit('refresh')
      await loadPools()
    },
    async error => {
      if (error instanceof ApiError && error.committed) {
        deletePoolDialog.value = false
        emit('refresh')
        await loadPools()
        emit('error', `${errorMessage(error)}（分组及渠道删除已写入，请刷新核对，请勿重复提交）`)
        return
      }
      emit('error', `删除分组失败：${errorMessage(error)}`)
    }
  )
}
</script>

<style scoped>
@reference "@/styles/index.css";

.pool-section {
  @apply [container-type:inline-size] [container-name:channel-pools];
}
.pool-filter-bar {
  @apply flex flex-1 flex-wrap items-center gap-2 min-w-60;
}
.pool-search-input {
  @apply flex-1 min-w-48 max-w-88;
}
.pool-status-filter {
  @apply shrink-0;
}
.pool-card-toggle {
  @apply flex items-center gap-2 [flex:1] min-w-0 min-h-9 text-start;
}
.section-header,
.vision-pool-header {
  @apply flex items-center justify-between gap-3 mb-3;
}
.section-heading-mark {
  @apply flex items-center gap-2 shrink-0;
}
.pool-header-actions {
  @apply flex flex-wrap items-center gap-2;
}
.section-inline-label {
  @apply [color:color-mix(in_srgb,_var(--foreground)_48%,_transparent)] [font-size:11px] [letter-spacing:0.04em] [text-transform:uppercase];
}
.section-header {
  @apply flex-wrap;
}
.pool-grid {
  @apply grid [grid-template-columns:repeat(2,_minmax(0,_1fr))] gap-4.5 items-start;
}
.pool-grid.is-single {
  @apply [grid-template-columns:minmax(0,_1fr)];
}
.pool-column {
  @apply flex flex-col gap-4.5 min-w-0;
}
.pool-card {
  @apply min-w-0 overflow-hidden [container-type:inline-size] [transition:border-color_0.2s_ease];
  /* 分组只留轻染色，防止外壳与渠道卡片叠成近乎不透明，并允许卡片采样页面背景。 */
  background-color: var(--group-card);
  backdrop-filter: none;
}
.pool-card :deep(.channel-row) {
  background-color: var(--card);
  backdrop-filter: blur(var(--surface-blur)) saturate(var(--surface-saturation));
}
.pool-card:hover {
  @apply [border-color:color-mix(in_srgb,_var(--primary)_40%,_transparent)];
}

.pool-card-header {
  @apply min-h-10.5 flex flex-wrap items-center justify-between gap-2.5 [padding:4px_9px_4px_12px] [border-bottom:1px_solid_color-mix(in_srgb,_var(--outline)_22%,_transparent)];
  background: color-mix(in srgb, var(--primary) 5.5%, var(--surface-variant));
}
.pool-card.is-collapsed .pool-card-header {
  @apply [border-bottom-color:transparent];
}
.pool-channel-count {
  @apply shrink-0 px-1 text-muted-foreground [font-size:0.75rem] whitespace-nowrap tabular-nums;
}
.pool-card.is-default .pool-card-header {
  background: color-mix(in srgb, var(--primary) 10%, var(--surface));
}
[data-theme-mode='dark'] .pool-card-header {
  background: color-mix(in srgb, var(--primary) 8%, var(--surface));
}
[data-theme-mode='dark'] .pool-card.is-default .pool-card-header {
  background: color-mix(in srgb, var(--primary) 14%, var(--surface));
}
.pool-card-toggle {
  min-width: min(12rem, 100%);
}
.pool-identity {
  @apply flex items-baseline gap-2 min-w-0;
}
.pool-name {
  @apply shrink-0 [max-width:65%] [font-size:0.875rem] [font-weight:650] [line-height:1.4] [letter-spacing:-0.01em] overflow-hidden text-ellipsis whitespace-nowrap;
}
.pool-rule {
  @apply block [font-size:0.6875rem] font-mono text-muted-foreground overflow-hidden text-ellipsis whitespace-nowrap;
}
.pool-card.is-default .pool-rule::before {
  @apply [content:'兜底_/_'] text-primary font-bold;
}
.pool-channel-list {
  @apply p-1 flex flex-col gap-1 min-h-10;
}
.pool-drag-item {
  @apply min-w-0;
}

/* 分组是凹下去的卡槽，酒红标题压在卡槽上沿。 */
[data-surface='antique'] .pool-card {
  border-color: color-mix(in srgb, var(--border) 74%, var(--group-card));
  border-radius: 15px 15px 8px 8px;
  corner-shape: scoop scoop bevel bevel;
  box-shadow:
    inset 0 2px 8px #17110d50,
    0 5px 12px #15100e35;
}
[data-theme-mode='dark'][data-surface='antique'] .pool-card {
  box-shadow:
    inset 0 3px 12px #040706b8,
    0 6px 14px #06090866;
}
[data-surface='antique'] .pool-card:hover {
  border-color: var(--border);
}
[data-surface='antique'] .pool-card .pool-card-header {
  --foreground: #f3e7d2;
  --muted-foreground: #dfcbb0;
  --primary: #ebca96;
  --primary-foreground: #38252c;
  --ring: var(--primary);
  --destructive: #f1a199;
  --muted: #ffffff19;
  --control-surface: color-mix(in srgb, #291a1e 72%, transparent);
  --control-muted-surface: color-mix(in srgb, #291a1e 62%, transparent);
  color: var(--foreground);
  padding-inline: 16px;
  border-bottom-color: #b48f5680;
  background-color: var(--antique-band, #49373a);
  background-image: var(--paper-grain);
}
[data-surface='antique'] .pool-name {
  color: var(--primary);
  letter-spacing: 0.035em;
}
[data-surface='antique'] .pool-card-toggle:focus-visible {
  outline-offset: -2px;
}
[data-surface='antique'] .pool-channel-list {
  padding: 12px;
  gap: 10px;
}
[data-surface='antique'] .vision-channel-list {
  background-color: var(--group-card);
}
[data-surface='antique'] .pool-card :deep(.channel-row) {
  backdrop-filter: none;
}
[data-surface='antique'] :is(.pool-channel-row, .vision-channel-row) {
  background-color: var(--card);
  border-radius: 6px;
  corner-shape: bevel;
}
[data-surface='antique'] :is(.pool-channel-row, .vision-channel-row):hover {
  border-color: var(--primary);
}
[data-surface='antique'] .pool-index {
  border-radius: 5px;
  corner-shape: bevel;
  background-color: var(--antique-band, #49373a);
  color: #f3dfbc;
}
/* 拖拽三态：拖起 / 落位占位 / 跟随指针。只改颜色与透明度，避免拖拽过程触发重排。 */
.pool-drag-item.pool-chosen {
  @apply cursor-grabbing;
}
.pool-drag-item.pool-chosen :deep(.channel-row),
.pool-drag-item.pool-chosen .pool-channel-row {
  @apply [border-color:color-mix(in_srgb,_var(--primary)_55%,_transparent)] [background:color-mix(in_srgb,_var(--primary)_6%,_transparent)];
}
.pool-drag-item.pool-ghost {
  @apply opacity-45;
}
.pool-drag-item.pool-ghost :deep(.channel-row),
.pool-drag-item.pool-ghost .pool-channel-row {
  @apply [border:1px_dashed_var(--primary)] [background:color-mix(in_srgb,_var(--primary)_4%,_transparent)];
}
.pool-drag-item.pool-dragging {
  @apply cursor-grabbing;
}
.pool-drag-item.pool-dragging :deep(.channel-row),
.pool-drag-item.pool-dragging .pool-channel-row {
  @apply border-primary shadow-popover;
}
.drag-handle {
  @apply cursor-grab;
}
.drag-handle:active {
  @apply cursor-grabbing;
}
.pool-channel-row,
.vision-channel-row {
  @apply flex items-center gap-2 min-w-0 [padding:8px_10px] [border:1px_solid_color-mix(in_srgb,_var(--outline)_20%,_transparent)] rounded-control cursor-pointer [transition:background_0.16s_ease,_border-color_0.16s_ease];
}
.pool-channel-row:hover,
.vision-channel-row:hover {
  @apply [background:color-mix(in_srgb,_var(--primary)_7%,_transparent)] [border-color:color-mix(in_srgb,_var(--primary)_40%,_transparent)];
}
.vision-channel-actions {
  @apply flex items-center gap-0.5 [flex:0_0_auto];
}
.pool-index {
  @apply inline-grid [place-items:center] w-5.5 h-5.5 [flex:0_0_auto] bg-primary text-primary-foreground [font-size:11px] font-extrabold font-mono [border:none] rounded-badge;
}
.pool-channel-main {
  @apply min-w-0 [flex:1] flex items-baseline [gap:7px] overflow-hidden;
}
.pool-channel-main span:first-child {
  @apply overflow-hidden text-ellipsis whitespace-nowrap;
}
.vision-pool-section {
  @apply mt-5.5 [padding:14px_0] [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_20%,_transparent)];
}
.vision-channel-list {
  @apply flex flex-col gap-1.5 p-2.5 [border:1px_solid_color-mix(in_srgb,_var(--outline)_24%,_transparent)] rounded-control [background:var(--surface)];
}
@container channel-pools (max-width: 1120px) {
  /* inline-size 容器不提供内容宽度，单列必须拉伸，避免缩放后卡片收缩到零宽。 */
  .pool-grid {
    @apply flex flex-col items-stretch;
  }
  .pool-column {
    @apply [display:contents];
  }
  .pool-card {
    @apply w-full;
  }
}
@media (max-width: 900px) {
  .section-header,
  .vision-pool-header {
    @apply items-start flex-col;
  }
  .pool-channel-row,
  .vision-channel-row {
    @apply flex-wrap;
  }
}

@media (prefers-reduced-motion: reduce) {
  .pool-card,
  .pool-channel-row,
  .vision-channel-row {
    @apply [transition:none]!;
  }
}
</style>
