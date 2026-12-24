<template>
  <div class="task" :class="{ active }" :style="{ '--tone': statusTone(step.status) }">
    <div v-if="sources.length" class="relay" :class="{ connected: sources.some(source => source.adjacent) }">
      <button
        v-for="source in sources"
        :key="source.task.step.nodeId"
        type="button"
        class="relay-chip"
        :class="{ flowing: active && source.task.step.status === 'completed' }"
        :style="{ '--source': statusTone(source.task.step.status) }"
        :title="`定位上游：${source.task.title} · ${source.task.step.model}`"
        :aria-label="`定位上游任务 ${source.task.number}：${source.task.title}，${source.label}`"
        @click="emit('locate', source.task)"
      >
        <UiIcon :icon="runStatusMeta(source.task.step.status).icon" :size="14" class="text-(--source)" />
        <span class="shrink-0 font-mono">{{ source.task.number }}</span>
        <span class="truncate">{{ source.task.step.model || source.task.title }}</span>
        <span class="wire" aria-hidden="true"></span>
        <span class="truncate">{{ step.model || task.title }}</span>
        <span class="shrink-0 font-medium">{{ source.label }}</span>
      </button>
    </div>
    <article
      :id="`monitor-task-${step.nodeId}`"
      tabindex="-1"
      class="task-card space-y-3 rounded-card p-3 text-sm wrap-anywhere shadow-sm sm:p-4"
    >
      <header class="flex items-start gap-2.5">
        <span class="number font-mono text-sm font-semibold">{{ task.number }}</span>
        <div class="min-w-0 flex-1 space-y-1.5">
          <div class="flex flex-wrap items-center justify-between gap-1.5">
            <h4 class="font-semibold leading-5">
              <button
                v-if="step.sessionId"
                type="button"
                class="inline-flex items-center gap-1.5 text-left hover:text-primary"
                :aria-label="`查看${task.title}的本机会话`"
                @click="emit('history', task)"
              >
                {{ task.title }} <UiIcon icon="mdi-chat-outline" :size="16" class="text-primary" />
              </button>
              <template v-else>{{ task.title }}</template>
            </h4>
            <UiBadge :color="status.color" :prepend-icon="status.icon">{{ status.label }}</UiBadge>
          </div>
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
            <span class="inline-flex min-w-0 items-center gap-1 font-mono font-medium text-foreground">
              <UiIcon icon="mdi-robot-outline" :size="15" class="text-(--tone)" />
              {{ step.model || '待确认模型' }}
            </span>
            <span class="inline-flex items-center gap-1">
              <UiIcon icon="mdi-brain" :size="14" />
              {{ step.thinkingLevel && step.thinkingLevel !== 'default' ? step.thinkingLevel : '客户端默认' }}
            </span>
          </div>
          <p v-if="step.requestedModel" class="text-xs text-warning">待确认切换到 {{ step.requestedModel }}</p>
        </div>
      </header>

      <div class="space-y-2 rounded-control border border-border/70 bg-background/55 p-2.5">
        <button
          type="button"
          class="flex w-full items-center gap-1.5 text-xs font-medium text-muted-foreground hover:text-primary"
          :aria-expanded="expanded"
          @click="expanded = !expanded"
        >
          <UiIcon icon="mdi-text" :size="16" />
          任务与附件
          <span v-if="node?.images?.length" class="inline-flex items-center gap-1 text-primary">
            <UiIcon icon="mdi-image-multiple-outline" :size="14" />{{ node.images.length }}
          </span>
          <span v-if="node?.paths?.length" class="inline-flex items-center gap-1">
            <UiIcon icon="mdi-paperclip" :size="14" />{{ node.paths.length }}
          </span>
          <span class="ml-auto">{{ expanded ? '收起' : '展开' }}</span>
          <UiIcon :icon="expanded ? 'mdi-chevron-up' : 'mdi-chevron-down'" :size="15" />
        </button>
        <div v-show="expanded" class="space-y-2">
          <p class="max-h-52 overflow-auto whitespace-pre-wrap text-sm leading-6">{{ node?.content }}</p>
          <p v-for="(path, index) in node?.paths" :key="index" class="flex gap-1 font-mono text-xs">
            <UiIcon icon="mdi-paperclip" :size="14" />{{ path }}
          </p>
          <TaskImages v-if="expanded && node?.images?.length" :model-value="node.images" readonly gallery />
          <p v-if="step.missingImages" class="text-xs text-warning">
            {{ step.missingImages }} 张图片未能保存，请在原生会话中查看。
          </p>
        </div>
      </div>

      <div v-if="step.progress" class="space-y-1 rounded-control border border-info/20 bg-info/5 p-2.5">
        <h5 class="flex items-center gap-1 text-xs font-medium text-info">
          <UiIcon icon="mdi-progress-clock" :size="15" />最近进展
        </h5>
        <p class="max-h-40 overflow-auto whitespace-pre-wrap leading-6">{{ step.progress }}</p>
      </div>
      <div v-if="step.reason || step.retryAt" class="rounded-control bg-warning/10 p-2.5 text-warning">
        <p v-if="step.reason" class="whitespace-pre-wrap">{{ step.reason }}</p>
        <p v-if="step.retryAt" class="text-xs">
          计划于 {{ formatShortDateTime(step.retryAt) }} 继续 · 已自动继续 {{ step.retries }} 次
        </p>
      </div>
      <div v-if="step.delivery" class="delivery space-y-1.5 rounded-control p-2.5">
        <h5 class="flex items-center gap-1 text-xs font-semibold text-(--tone)">
          <UiIcon icon="mdi-clipboard-check-outline" :size="16" />
          {{ step.status === 'completed' ? '交付结果' : '已收到交付，待确认' }}
        </h5>
        <p class="max-h-52 overflow-auto whitespace-pre-wrap leading-6">{{ step.delivery }}</p>
      </div>
      <p v-if="step.queuedMessage" class="flex items-center gap-1 text-xs text-primary" role="status">
        <UiIcon icon="mdi-clock-outline" :size="15" /> 有一条补充消息待发送
      </p>
      <slot :step="step" />
      <footer v-if="step.sessionId" class="flex flex-wrap items-center gap-1 border-t border-border/60 pt-2">
        <UiIcon icon="mdi-link-variant" :size="14" class="text-muted-foreground" />
        <code class="min-w-0 flex-1 truncate text-xs text-muted-foreground" :title="step.sessionId">{{
          step.sessionId
        }}</code>
        <UiButton
          variant="tonal"
          color="primary"
          size="x-small"
          prepend-icon="mdi-chat-outline"
          @click="emit('history', task)"
          >查看会话</UiButton
        >
        <UiButton
          variant="text"
          size="x-small"
          prepend-icon="mdi-content-copy"
          @click="copyText(step.takeover || step.sessionId, step.takeover ? '已复制原生接管命令' : '已复制会话 ID')"
          >{{ step.takeover ? '复制接管命令' : '复制会话 ID' }}</UiButton
        >
      </footer>
    </article>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import TaskImages from '@/features/agentflow/components/TaskImages.vue'
import { statusTone, type MonitorTask, type RelaySource } from '@/features/agentflow/utils/execution'
import { runStatusMeta } from '@/features/agentflow/utils/graph'
import { useClipboard } from '@/shared/composables/useClipboard'
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { formatShortDateTime } from '@/shared/utils/datetime'
import type { AgentStep } from '@/types/agent-flow'

const props = defineProps<{ task: MonitorTask; sources: RelaySource[]; live: boolean }>()
const emit = defineEmits<{ locate: [source: MonitorTask]; history: [task: MonitorTask] }>()
defineSlots<{ default(props: { step: AgentStep }): unknown }>()
const { copyText } = useClipboard()
const expanded = ref(true)
const step = computed(() => props.task.step)
const node = computed(() => props.task.node)
const status = computed(() => runStatusMeta(step.value.status))
const active = computed(() => props.live && ['running', 'dispatching'].includes(step.value.status))
</script>

<style scoped>
.task {
  --tint: color-mix(in srgb, var(--tone) 8%, transparent);
  --rim: color-mix(in srgb, var(--tone) 36%, var(--border));
}
.task + .task > .task-card:first-child {
  margin-top: 0.75rem;
}
.task-card {
  background:
    linear-gradient(110deg, var(--tint), transparent 70%) top / 100% 5rem no-repeat,
    var(--surface);
  border: 1px solid var(--rim);
  border-left: 3px solid var(--tone);
  scroll-margin: 6rem;
  transition: border-color 250ms;
}
.task-card:focus {
  outline: 2px solid var(--tone);
  outline-offset: 2px;
}
.number {
  display: grid;
  place-items: center;
  flex: none;
  width: 2.25rem;
  height: 2.25rem;
  border-radius: 50%;
  background: var(--tint);
  border: 1px solid var(--rim);
}
.active .number {
  background: var(--primary);
  color: var(--primary-foreground);
}
.delivery {
  background: var(--tint);
}
.relay {
  position: relative;
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 0.375rem;
  padding: 0.875rem 0;
}
.relay::before {
  content: '';
  position: absolute;
  bottom: 0;
  height: 0.875rem;
  width: 2px;
  background: var(--rim);
}
.relay.connected::before {
  height: 100%;
}
.relay::after {
  content: '';
  position: absolute;
  bottom: 0;
  border: solid transparent;
  border-width: 0.35rem 0.3rem 0;
  border-top-color: var(--tone);
}
.relay-chip {
  position: relative;
  min-width: 0;
  max-width: 100%;
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  font-size: 0.75rem;
  border: 1px solid var(--rim);
  border-radius: 2rem;
  padding: 0.375rem 0.75rem;
  background: var(--surface);
  cursor: pointer;
}
.relay-chip:focus-visible,
.relay-chip:hover {
  border-color: var(--tone);
}
.wire {
  position: relative;
  flex: none;
  width: 2.25rem;
  height: 2px;
  background: linear-gradient(to right, var(--source), var(--tone));
}
.wire::after {
  content: '';
  position: absolute;
  right: 0;
  top: -2px;
  width: 6px;
  height: 6px;
  transform: rotate(45deg);
  border: solid var(--tone);
  border-width: 2px 2px 0 0;
}
@media (prefers-reduced-motion: no-preference) {
  .active .number {
    animation: pulse 2s ease-out infinite;
  }
  .flowing .wire::before {
    content: '';
    position: absolute;
    top: -2px;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--tone);
    animation: relay 1.6s ease-in-out infinite;
  }
}
@keyframes pulse {
  from {
    box-shadow: 0 0 0 0 var(--rim);
  }
  to {
    box-shadow: 0 0 0 8px transparent;
  }
}
@keyframes relay {
  0% {
    opacity: 0;
  }
  30%,
  70% {
    opacity: 1;
  }
  100% {
    transform: translateX(1.85rem);
    opacity: 0;
  }
}
</style>
