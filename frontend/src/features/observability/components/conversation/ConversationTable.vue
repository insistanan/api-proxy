<template>
  <section aria-label="对话列表">
    <UiDataTable
      v-model:page="page"
      v-model:items-per-page="itemsPerPage"
      server
      row-clickable
      :items-length="total"
      :items-per-page-options="[10, 25, 50, 100]"
      :headers="headers"
      :items="items"
      :loading="loading"
      item-key="id"
      density="compact"
      class="conversation-table"
      @row-click="emit('open-detail', $event)"
    >
      <template #[`item.identity`]="{ item }">
        <div class="conversation-identity">
          <div class="flex items-center gap-1.5 min-w-0">
            <button type="button" class="conversation-title" title="查看对话详情" @click="emit('open-detail', item)">
              {{ displayConversationName(item) }}
            </button>
            <span
              v-if="conversationPrompts(item).length > 1"
              class="shrink-0 rounded-badge bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground"
            >
              {{ conversationPrompts(item).length }} 轮
            </span>
          </div>
          <div
            v-if="secondaryPrompt(item)"
            class="conversation-prompt-text text-xs text-muted-foreground"
            :title="secondaryPrompt(item)"
          >
            {{ secondaryPrompt(item) }}
          </div>
          <div class="conversation-id-row">
            <span class="conversation-id font-mono" :title="item.id">{{ formatConversationID(item.id) }}</span>
            <UiButton
              icon="mdi-content-copy"
              size="x-small"
              variant="text"
              color="primary"
              :aria-label="`复制对话 ID ${item.id}`"
              title="复制完整 ID"
              @click="emit('copy-id', item.id)"
            />
          </div>
        </div>
      </template>

      <template #[`item.protocol`]="{ item }">
        <div class="protocol-model">
          <UiBadge size="x-small" variant="tonal" class="uppercase">{{ item.apiKind }}</UiBadge>
          <span class="model-name">{{ formatModelChain(item) }}</span>
        </div>
      </template>

      <template #[`item.activity`]="{ item }">
        <div v-if="item.isSending" class="activity-active">
          <UiBadge size="small" color="success" variant="tonal" prepend-icon="mdi-loading" class="sending-chip">
            <template v-if="(item.activeRequests || 0) > 1">{{ item.activeRequests }} 个请求进行中</template>
            <template v-else>请求进行中</template>
          </UiBadge>
          <span v-if="formatDurationSince(item.lastRequestAt, now)" class="text-xs text-muted-foreground">
            最近发起于 {{ formatDurationSince(item.lastRequestAt, now) }}前
          </span>
        </div>
        <span v-else class="text-xs text-muted-foreground">
          {{ formatIdleText(item, now) }}
        </span>
      </template>

      <template #[`item.requests`]="{ item }">
        <div class="request-stats">
          <span
            ><strong>{{ item.requestCount }}</strong> 请求</span
          >
          <span :class="item.errorCount > 0 ? 'text-destructive' : 'text-muted-foreground'">
            <strong>{{ item.errorCount }}</strong> 错误
          </span>
        </div>
      </template>

      <template #[`item.routing`]="{ item }">
        <div class="routing-summary">
          <div v-if="item.lastResolved" class="routing-line">
            <span class="routing-label">最近</span>
            <span
              >#{{ item.lastResolved.channelIndex }} {{ item.lastResolved.channelName || item.lastResolved.kind }}</span
            >
          </div>
          <div v-else class="text-muted-foreground">尚未解析</div>
          <div v-if="item.routeOverride" class="routing-line text-primary">
            <span class="routing-label">固定</span>
            <span
              >#{{ item.routeOverride.channelIndex }}
              {{ item.routeOverride.channelName || item.routeOverride.kind }}</span
            >
          </div>
          <div v-else class="text-xs text-muted-foreground">默认调度</div>
        </div>
      </template>

      <template #[`item.timestamps`]="{ item }">
        <div class="timestamp-summary">
          <span>{{ formatConversationDateTime(item.firstSeenAt) }}</span>
          <span class="text-xs text-muted-foreground">活动 {{ formatConversationDateTime(item.lastSeenAt) }}</span>
        </div>
      </template>

      <template #[`item.actions`]="{ item }">
        <div class="conversation-actions">
          <UiButton
            icon="mdi-history"
            size="small"
            variant="text"
            title="查看上下文与轨迹"
            aria-label="查看上下文与轨迹"
            @click="emit('open-trace', item)"
          />
          <UiButton
            icon="mdi-pencil"
            size="small"
            variant="text"
            title="命名"
            aria-label="命名对话"
            @click="emit('open-name', item)"
          />
          <UiButton
            icon="mdi-swap-horizontal"
            size="small"
            variant="text"
            title="固定渠道"
            aria-label="固定渠道"
            @click="emit('open-route', item)"
          />
          <UiButton
            v-if="item.routeOverride"
            icon="mdi-close"
            size="small"
            variant="text"
            color="warning"
            title="清除固定渠道"
            aria-label="清除固定渠道"
            @click="emit('clear-route', item)"
          />
          <span class="mx-0.5 h-4 w-px bg-border/80" aria-hidden="true"></span>
          <UiButton
            icon="mdi-delete"
            size="small"
            variant="text"
            color="error"
            title="删除"
            aria-label="删除对话"
            @click="emit('open-delete', item)"
          />
        </div>
      </template>
    </UiDataTable>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiDataTable from '@/shared/ui/data/DataTable.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import type { ConversationEntry } from '@/types'
import {
  conversationPrompts,
  displayConversationName,
  formatConversationDateTime,
  formatConversationID,
  formatDurationSince,
  formatIdleText,
  formatModelChain
} from '@/features/observability/utils/conversationPresentation'

const page = defineModel<number>('page', { required: true })
const itemsPerPage = defineModel<number>('itemsPerPage', { required: true })
defineProps<{ items: ConversationEntry[]; total: number; loading: boolean; now: number }>()
const emit = defineEmits<{
  'open-detail': [item: ConversationEntry]
  'copy-id': [id: string]
  'open-trace': [item: ConversationEntry]
  'open-name': [item: ConversationEntry]
  'open-route': [item: ConversationEntry]
  'clear-route': [item: ConversationEntry]
  'open-delete': [item: ConversationEntry]
}>()

const secondaryPrompt = (item: ConversationEntry) => {
  const first = conversationPrompts(item)[0]?.trim() || ''
  if (!first) return ''
  const title = displayConversationName(item).trim()
  return first === title ? '' : first
}

const headers = [
  { title: '对话与摘要', key: 'identity', sortable: false },
  { title: '协议 / 模型', key: 'protocol', sortable: false, width: 220 },
  { title: '活动状态', key: 'activity', sortable: false, width: 120 },
  { title: '请求统计', key: 'requests', sortable: false, width: 92 },
  { title: '渠道路由', key: 'routing', sortable: false, width: 220 },
  { title: '创建 / 活动时间', key: 'timestamps', sortable: false, width: 150 },
  { title: '操作', key: 'actions', sortable: false, width: 196 }
]
</script>

<style scoped src="@/features/observability/styles/conversations.css"></style>
