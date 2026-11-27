<template>
  <UiAccordionItem title="最近路由与任务反馈" @group:selected="$event.value && emit('refresh')">
    <div class="px-4 pt-3 pb-4">
      <section class="intent-stack">
        <div class="flex justify-end">
          <UiButton size="small" variant="text" :loading="eventsLoading" @click="emit('refresh')">刷新记录</UiButton>
        </div>
        <EmptyState
          v-if="!events.length"
          variant="inline"
          icon="mdi-history"
          title="暂无路由记录"
          description="先保存并启用意图匹配，再发送新任务，这里会记录实际命中的分组与判断耗时。"
        />
        <div v-for="event in events" :key="event.requestId" class="intent-event">
          <div>
            {{
              event.target.poolId
                ? (event.decision.trace?.groups.find(group => group.poolId === event.target.poolId)?.name ??
                  poolName(event.target.poolId))
                : '未确认执行目标'
            }}
            · {{ event.target.model || '未记录模型' }} ·
            {{ event.success ? '已交付' : event.status === 'pending' ? '已确认目标，未记录完成' : '未完成' }}
          </div>
          <div v-if="event.decision.task" class="text-sm">
            {{ taskName(event.decision.task) }} · {{ tierName(event.decision.tier) }}
          </div>
          <div class="text-xs text-muted-foreground">
            {{
              event.decision.trace?.classified
                ? '已执行分类'
                : event.decision.trace
                  ? '本轮未分类'
                  : '旧记录未保存分类过程'
            }}
            · {{ event.decision.reason
            }}<template v-if="event.decision.trace?.classified"> · {{ event.decision.durationMs }} ms</template>
          </div>
          <div class="text-xs text-muted-foreground">
            {{ event.requestId }} · {{ formatDateTime(event.at) }}
          </div>
          <details class="intent-event-detail" @toggle="toggleEvent(event.requestId, $event)">
            <summary>查看输入与匹配过程</summary>
            <IntentMatchTrace
              v-if="expandedEvents.has(event.requestId)"
              :decision="event.decision"
              :tasks="tasks"
              :target="event.target"
            />
          </details>
          <div v-if="event.success && !event.control && event.feedback === undefined" class="flex gap-2 mt-2">
            <UiButton size="small" variant="text" :disabled="feedbackBusy" @click="emit('feedback', event, true)"
              >效果满意</UiButton
            >
            <UiButton size="small" variant="text" :disabled="feedbackBusy" @click="emit('feedback', event, false)"
              >效果不满意</UiButton
            >
          </div>
          <span v-else-if="event.feedback !== undefined" class="text-xs"
            >已记录：{{ event.feedback ? '满意' : '不满意' }}</span
          >
          <details
            v-if="event.decision.trace?.input && !event.decision.trace.truncated && !event.control"
            class="mt-2"
          >
            <summary class="cursor-pointer text-xs">纠正任务类别</summary>
            <div class="intent-stack mt-3">
              <UiSelect
                v-model="correctionTasks[event.requestId]"
                :items="correctionOptions"
                item-title="name"
                item-value="id"
                label="实际任务"
              />
              <p class="text-xs text-muted-foreground">
                仅保存脱敏后的输入为待审核样本。到数据集页审核、调整用途并重新发布索引后才影响匹配；满意反馈只影响分组排序。
              </p>
              <UiButton
                size="small"
                variant="tonal"
                :disabled="!correctionTasks[event.requestId] || feedbackBusy"
                @click="emit('correct', event)"
                >保存待审核纠正样本</UiButton
              >
              <span v-if="correctionSaved[event.requestId]" class="text-xs"
                >已保存到 {{ correctionSaved[event.requestId] }}，请到数据集页审核。</span
              >
            </div>
          </details>
        </div>
      </section>
    </div>
  </UiAccordionItem>
</template>
<script setup lang="ts">
import { toRef } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { formatDateTime } from '@/shared/utils/datetime'
import type { IntentEvent, IntentTask } from '@/features/channels/services/intent'
import { useIntentLabels } from '@/features/channels/composables/useIntentLabels'
import IntentMatchTrace from '@/features/channels/components/routing/IntentMatchTrace.vue'

const props = defineProps<{
  events: IntentEvent[]
  eventsLoading: boolean
  feedbackBusy: boolean
  correctionSaved: Record<string, string>
  correctionOptions: { id: string; name: string }[]
  pools: { id: string; name: string }[]
  tasks: IntentTask[]
}>()
const expandedEvents = defineModel<Set<string>>('expandedEvents', { required: true })
const correctionTasks = defineModel<Record<string, string>>('correctionTasks', { required: true })
const emit = defineEmits<{
  refresh: []
  feedback: [event: IntentEvent, good: boolean]
  correct: [event: IntentEvent]
}>()
const { poolName, taskName, tierName } = useIntentLabels(toRef(() => props.pools), toRef(() => props.tasks))
function toggleEvent(id: string, event: Event) {
  if ((event.currentTarget as HTMLElement).hasAttribute('open')) expandedEvents.value.add(id)
  else expandedEvents.value.delete(id)
}
</script>
<style scoped>
@reference "@/styles/index.css";

.intent-stack {
  @apply grid min-w-0 gap-4;
}
.intent-event-detail {
  @apply min-w-0;
}
.intent-event-detail > summary {
  @apply cursor-pointer [padding:12px_0] min-h-11;
}
.intent-event {
  @apply grid gap-1.5 [padding:16px_0] [border-bottom:1px_solid_color-mix(in_srgb,_var(--outline)_20%,_transparent)] [overflow-wrap:anywhere];
}
</style>
