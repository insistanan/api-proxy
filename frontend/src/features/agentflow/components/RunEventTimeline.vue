<template>
  <section class="flex h-full min-h-0 flex-col rounded-card border border-border bg-(--surface)">
    <header class="flex items-center justify-between gap-2 border-b border-border px-4 py-3">
      <div class="flex items-center gap-2">
        <UiIcon icon="mdi-history" :size="18" color="primary" />
        <h3 class="text-sm font-semibold">实时事件流</h3>
        <span class="text-xs text-muted-foreground">{{ events.length }} 条</span>
      </div>
      <UiBadge v-if="streaming" color="primary" prepend-icon="mdi-loading" size="x-small">实时连接</UiBadge>
      <UiBadge v-else color="secondary" size="x-small">已静默</UiBadge>
    </header>

    <div v-if="!events.length" class="flex flex-1 flex-col items-center justify-center px-4 py-10 text-center">
      <UiIcon icon="mdi-clock-outline" :size="28" class="mb-2 text-muted-foreground/60" />
      <p class="text-sm text-muted-foreground">等待智能体反馈关键进展、决策或交付结果</p>
    </div>

    <ol v-else class="flex-1 space-y-2.5 overflow-y-auto p-3.5 text-sm">
      <li
        v-for="ev in events"
        :key="ev.id"
        class="rounded-control border border-border/80 bg-background/60 px-3 py-2.5"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-1.5">
            <UiIcon :icon="eventMeta(ev).icon" :size="15" :color="eventMeta(ev).color" />
            <span class="text-xs font-semibold">{{ eventMeta(ev).label }}</span>
            <span v-if="ev.toolName" class="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground">
              {{ ev.toolName }}
            </span>
          </div>
          <time class="text-[11px] tabular-nums text-muted-foreground">
            {{ formatClockTime(ev.createdAt, undefined, true) }}
          </time>
        </div>

        <p v-if="ev.nodeId" class="mt-1 truncate text-xs text-muted-foreground">{{ taskName(ev.nodeId) }}</p>
        <p v-if="ev.sessionId" class="mt-1.5 font-mono text-xs text-muted-foreground break-all">
          Session: {{ ev.sessionId }}
        </p>
        <p v-if="ev.toolTarget" class="mt-1 font-mono text-xs text-muted-foreground break-all">
          {{ ev.toolTarget }}
        </p>
        <p v-if="ev.text" class="mt-1.5 whitespace-pre-wrap break-words text-xs leading-5 text-foreground">
          {{ ev.text }}
        </p>

        <div v-if="ev.decision" class="mt-2 space-y-1.5 rounded-control border border-warning/40 bg-warning/5 p-2.5">
          <p class="text-xs font-semibold text-foreground">{{ ev.decision.question }}</p>
          <ul v-if="ev.decision.options?.length" class="space-y-1">
            <li
              v-for="opt in ev.decision.options"
              :key="opt.id"
              class="rounded border border-border/70 bg-(--surface) px-2 py-1.5 text-xs"
            >
              <div class="flex items-center gap-1.5">
                <span class="font-mono font-semibold text-primary">{{ opt.id }}</span>
                <span class="font-medium text-foreground">{{ opt.label }}</span>
                <UiBadge v-if="opt.recommended" color="primary" size="x-small">推荐</UiBadge>
              </div>
              <p v-if="opt.reason" class="mt-0.5 text-[11px] text-muted-foreground">{{ opt.reason }}</p>
            </li>
          </ul>
        </div>
      </li>
    </ol>
  </section>
</template>

<script setup lang="ts">
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import { formatClockTime } from '@/shared/utils/datetime'
import type { AgentFlowNode, AgentRunEvent } from '@/types/agent-flow'

const props = defineProps<{
  events: AgentRunEvent[]
  streaming: boolean
  nodes?: AgentFlowNode[]
}>()

function taskName(id: string) {
  return props.nodes?.find(node => node.id === id)?.title || id
}

function eventMeta(ev: AgentRunEvent): { label: string; icon: string; color: string } {
  switch (ev.type) {
    case 'session_ready':
      return { label: '会话已就绪', icon: 'mdi-link-variant', color: 'primary' }
    case 'delta_text':
      return ev.channel === 'thinking'
        ? { label: '思考过程', icon: 'mdi-brain', color: 'secondary' }
        : { label: '执行进展', icon: 'mdi-text', color: 'primary' }
    case 'tool_call':
      return { label: '工具调用', icon: 'mdi-wrench', color: 'info' }
    case 'decision_needed':
      return { label: '等待决策', icon: 'mdi-help-circle', color: 'warning' }
    case 'completed':
      return { label: '已完成', icon: 'mdi-check-circle', color: 'success' }
    case 'failed':
      return { label: '执行失败', icon: 'mdi-alert-circle', color: 'error' }
    case 'cancelled':
      return { label: '已取消', icon: 'mdi-stop-circle', color: 'secondary' }
  }
}
</script>
