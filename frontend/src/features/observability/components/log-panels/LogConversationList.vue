<template>
  <aside class="system-list" aria-label="日志会话列表">
    <div class="system-list-heading">
      <strong>历史会话</strong><span>{{ logs.conversations.length }} / {{ logs.totalConversations ?? '—' }}</span>
    </div>
    <div class="system-list-scroll">
      <EmptyState
        v-if="logs.listLoading && !logs.conversations.length"
        variant="inline"
        icon="mdi-progress-clock"
        title="正在加载会话…"
      />
      <EmptyState
        v-else-if="!logs.conversations.length"
        variant="inline"
        icon="mdi-history"
        title="暂无会话日志"
        description="当前筛选条件下没有会话记录，可放宽筛选或稍后刷新。"
      />
      <button
        v-for="group in logs.conversations"
        :key="group.key"
        type="button"
        class="conversation-entry"
        :class="{ selected: group.key === logs.selectedKey }"
        :aria-pressed="group.key === logs.selectedKey"
        @click="logs.selectConversation(group)"
      >
        <div class="entry-heading">
          <span :title="group.name || group.title || group.key">{{ conversationTitle(group) }}</span>
          <span class="entry-time">{{ formatClockTime(group.latest.timestamp) }}</span>
        </div>
        <div class="entry-model">
          {{ clientLabel(group.latest.clientFamily || group.latest.client) }} ·
          {{ group.latest.model || entryLabel(group.latest.apiType) }}
        </div>
        <div class="entry-channel">{{ group.latest.channelName || '渠道未知' }} · {{ group.key.slice(-12) }}</div>
        <div class="entry-meta">
          <span>{{ group.requestCount }} 次调用</span>
          <span :class="colorClass(logStatus(group.latest).color)">最近：{{ logStatus(group.latest).label }}</span>
        </div>
      </button>
      <UiButton
        v-if="logs.nextConversationCursor"
        block
        variant="text"
        :loading="logs.listLoading"
        @click="logs.loadConversations(true)"
        >加载更多会话</UiButton
      >
    </div>
  </aside>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import { colorClass } from '@/shared/ui/variants'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { logStatus } from '@/features/observability/utils/logConversation'
import { formatClockTime } from '@/shared/utils/datetime'
import { conversationTitle, clientLabel, entryLabel } from '@/features/observability/utils/conversationLabels'
import { useLogsStore } from '@/features/observability/stores/logs'

const logs = useLogsStore()
</script>

<style scoped>
@reference "@/styles/index.css";

.system-list {
  @apply flex flex-col min-w-0 min-h-0 border-r border-border pr-3;
}
.system-list-heading {
  @apply flex items-center justify-between gap-2 px-3 py-2 text-xs text-muted-foreground shrink-0;
}
.system-list-heading strong {
  @apply font-medium;
}
.system-list-heading span {
  @apply tabular-nums;
}
.system-list-scroll {
  @apply flex-1 min-h-0 overflow-auto;
  scrollbar-gutter: stable;
}
.conversation-entry {
  @apply block w-full text-left text-foreground [padding:12px] mb-1 rounded-control [background:transparent] border border-transparent cursor-pointer;
  transition:
    background-color 160ms var(--ease-out),
    border-color 160ms var(--ease-out);
}
.conversation-entry:hover {
  @apply [background:color-mix(in_srgb,_var(--primary)_5%,_transparent)];
}
.conversation-entry.selected {
  @apply bg-primary/8 border-primary/20;
}
.conversation-entry:focus-visible {
  @apply [outline:2px_solid_var(--primary)] [outline-offset:-2px];
}
.entry-heading,
.entry-meta {
  @apply flex justify-between gap-3;
}
.entry-heading > span:first-child {
  @apply overflow-hidden text-ellipsis whitespace-nowrap text-[13px] font-semibold;
}
.entry-time,
.entry-meta {
  @apply [font-size:12px];
}
.entry-channel {
  @apply [font-size:12px] [color:color-mix(in_srgb,_var(--foreground)_55%,_transparent)] mb-2;
}
.entry-time {
  @apply shrink-0;
}
.entry-model {
  @apply [margin:5px_0_6px] text-xs truncate;
}
.entry-time,
.entry-model,
.entry-meta {
  @apply [color:color-mix(in_srgb,_var(--foreground)_75%,_transparent)];
}
@media (max-width: 700px) {
  .system-list {
    @apply border-r-0 border-b pr-0 pb-2;
  }
  .system-list-heading {
    @apply py-1;
  }
  .system-list-scroll {
    @apply flex gap-2 overflow-x-auto;
  }
  .conversation-entry {
    @apply [flex:0_0_220px] mb-0 py-2;
  }
  .entry-channel {
    @apply hidden;
  }
}
@media (prefers-reduced-motion: reduce) {
  .conversation-entry {
    transition: none;
  }
}
</style>
