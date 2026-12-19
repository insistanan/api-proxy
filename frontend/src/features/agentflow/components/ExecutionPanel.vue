<template>
  <section class="space-y-3" aria-label="运行控制">
    <div v-if="!run.completedAt" class="flex flex-wrap items-center gap-2">
      <UiButton
        v-if="!plan.control || plan.control === 'hold'"
        size="small"
        variant="outlined"
        prepend-icon="mdi-pause-circle"
        :disabled="busy"
        @click="submit({ action: 'pause' })"
        >暂停全部</UiButton
      >
      <UiButton
        v-if="canResumeAll"
        size="small"
        color="primary"
        prepend-icon="mdi-play-circle"
        :disabled="busy"
        @click="submit({ action: 'resume' })"
        >继续编排</UiButton
      >
      <UiButton
        v-if="plan.control !== 'stop'"
        size="small"
        variant="text"
        color="error"
        prepend-icon="mdi-stop-circle"
        :disabled="busy"
        @click="stop()"
        >停止全部</UiButton
      >
    </div>
    <UiAlert v-if="plan.control === 'hold' && !run.completedAt" type="warning"
      >网关已重启，后续调度已暂停。继续编排后，已暂停或中断的任务仍需单独继续。</UiAlert
    >
    <UiAlert v-if="plan.steps.some(step => step.status === 'unknown')" type="warning"
      >请先在原生客户端核对执行和排队情况，再点「核对轮次」。暂停或停止会中断整个原生会话，请勿同时发送新消息。</UiAlert
    >
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <section v-for="group in groups" :key="group.key" class="rounded-card border border-border bg-muted/35">
      <button
        type="button"
        class="flex w-full items-center gap-2.5 rounded-card p-3 text-left hover:bg-muted/60"
        :aria-expanded="!closed.has(group.key)"
        @click="toggle(group.key)"
      >
        <span class="grid size-10 shrink-0 place-items-center rounded-card bg-primary/10 text-primary">
          <UiIcon icon="mdi-robot-outline" :size="24" />
        </span>
        <span class="min-w-0 flex-1 space-y-1">
          <span class="flex items-center gap-2 text-sm font-semibold">
            <span class="truncate">{{ group.title }}</span>
            <UiBadge size="x-small" color="primary">{{ group.client }}</UiBadge>
          </span>
          <span class="flex items-center gap-1 text-xs text-muted-foreground">
            <UiIcon icon="mdi-folder-open" :size="14" />
            <span class="truncate font-mono" :title="group.workspace">{{ group.workspace }}</span>
          </span>
        </span>
        <span class="flex shrink-0 flex-col gap-1.5 text-xs tabular-nums text-muted-foreground">
          {{ group.done }} / {{ group.tasks.length }} 已完成
          <span
            class="flex h-1.5 w-full overflow-hidden rounded-full"
            :class="{ 'gap-0.5': group.tasks.length <= 20 }"
            aria-hidden="true"
          >
            <span
              v-for="{ task } in group.tasks"
              :key="task.step.nodeId"
              class="flex-1"
              :style="{ background: statusTone(task.step.status) }"
            ></span>
          </span>
        </span>
        <UiIcon :icon="closed.has(group.key) ? 'mdi-chevron-right' : 'mdi-chevron-down'" :size="18" />
      </button>
      <div v-show="!closed.has(group.key)" class="px-2 pb-2 sm:px-3 sm:pb-3">
        <ExecutionTask
          v-for="{ task, sources } in group.tasks"
          :key="task.step.nodeId"
          v-slot="{ step }"
          :task="task"
          :sources="sources"
          :live="live && !closed.has(group.key)"
          @locate="locate"
        >
          <div v-if="step.decision" class="space-y-2 rounded-control border border-warning/40 bg-warning/5 p-3">
            <UiBadge color="warning" prepend-icon="mdi-help-circle">决策请求</UiBadge>
            <p class="whitespace-pre-wrap font-medium">{{ step.decision.question }}</p>
            <div class="flex flex-wrap gap-2">
              <UiButton
                v-for="option in step.decision.options"
                :key="option.id"
                variant="outlined"
                size="small"
                :disabled="busy || !canResume(step)"
                @click="edit(step, `${option.id}：${option.label}`)"
                >{{ option.id }} · {{ option.label }}</UiButton
              >
            </div>
          </div>
          <div v-if="!finished(step)" class="flex flex-wrap gap-2">
            <UiButton v-if="canResume(step)" size="small" color="primary" :disabled="busy" @click="edit(step)">{{
              step.decision ? '回答并继续' : '继续 / 补充指令'
            }}</UiButton>
            <UiButton
              v-if="canPause(step)"
              size="small"
              variant="outlined"
              :disabled="busy"
              @click="submit({ action: 'pause', nodeId: step.nodeId })"
              >{{ step.intent === 'pause' ? '重试暂停' : '暂停任务' }}</UiButton
            >
            <UiButton
              v-if="['unknown', 'pausing', 'stopping', 'dispatching', 'running'].includes(step.status)"
              size="small"
              variant="outlined"
              :disabled="busy"
              @click="submit({ action: 'check', nodeId: step.nodeId })"
              >核对轮次</UiButton
            >
            <UiButton
              v-if="step.intent !== 'stop' || step.status === 'unknown'"
              color="error"
              size="small"
              variant="text"
              :disabled="busy"
              @click="stop(step.nodeId)"
              >{{ step.intent === 'stop' ? '重试停止' : '停止任务' }}</UiButton
            >
          </div>
        </ExecutionTask>
      </div>
    </section>
    <AppDialog
      :model-value="!!target"
      title="继续任务"
      :confirm="{ text: '发送并继续', loading: busy, disabled: !!target?.decision && !input.trim() }"
      @update:model-value="target = undefined"
      @confirm="resume"
    >
      <div v-if="target" class="space-y-4">
        <p v-if="target.decision" class="whitespace-pre-wrap">{{ target.decision.question }}</p>
        <UiTextarea
          v-if="target.sent"
          v-model="input"
          :label="target.decision ? '回答' : '补充指令'"
          placeholder="留空发送「继续」"
        />
        <UiInput v-model.trim="model" label="手动更换模型（可选）" :placeholder="target.model" />
        <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      </div>
    </AppDialog>
    <ConfirmDialog v-bind="dialog" />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, reactive, ref } from 'vue'
import { agentFlowApi } from '@/api/agent-flow'
import { apiErrorText } from '@/shared/services/http'
import { useConfirm } from '@/shared/composables/useConfirm'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import ExecutionTask from '@/features/agentflow/components/ExecutionTask.vue'
import { executionGroups, statusTone, type MonitorTask } from '@/features/agentflow/utils/execution'
import { matchesManagedRun } from '@/features/agentflow/utils/graph'
import type { AgentStep, AgentRun, AgentControl } from '@/types/agent-flow'

const props = defineProps<{ run: AgentRun; plan: NonNullable<AgentRun['execution']>; live: boolean }>()
const emit = defineEmits<{ update: [run: AgentRun] }>()
const { askConfirm, dialog } = useConfirm()
const closed = reactive(new Set<string>())

const error = ref('')
const busy = ref(false)
const input = ref('')
const model = ref('')
const target = ref<AgentStep>()
const finished = (step: AgentStep) => ['failed', 'completed', 'cancelled', 'blocked'].includes(step.status)
const canPause = (step: AgentStep) =>
  step.status === 'unknown'
    ? step.intent !== 'stop' && props.plan.control !== 'stop'
    : !step.intent && !props.plan.control && ['pending', 'running', 'dispatching', 'retrying'].includes(step.status)
const canResume = (step: AgentStep) =>
  !props.plan.control && ['paused', 'waiting_decision', 'interrupted', 'retrying'].includes(step.status)
const canResumeAll = computed(
  () =>
    !!props.plan.control &&
    props.plan.control !== 'stop' &&
    !props.plan.steps.some(step => ['pausing', 'stopping', 'unknown'].includes(step.status))
)
const groups = computed(() => executionGroups(props.plan.steps, props.run.graph.nodes))

async function locate(source: MonitorTask) {
  closed.delete(source.group)
  await nextTick()
  const card = document.getElementById(`monitor-task-${source.step.nodeId}`)
  card?.focus({ preventScroll: true })
  card?.scrollIntoView({ block: 'center' })
}

function toggle(key: string) {
  if (closed.has(key)) closed.delete(key)
  else closed.add(key)
}

function edit(step: AgentStep, reply = '') {
  error.value = ''
  input.value = reply || step.input || ''
  model.value = ''
  target.value = step
}

async function submit(command: AgentControl, run = props.run) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await agentFlowApi.control(run, command)
    if (!matchesManagedRun(result, run.id) || (command.action !== 'check' && result.updatedAt <= run.updatedAt)) {
      throw new Error('未收到本次操作的完整运行记录')
    }
    emit('update', result)
    target.value = undefined
  } catch (cause) {
    error.value = `${apiErrorText(cause)}。请核对最新运行状态。`
  } finally {
    busy.value = false
  }
}

function resume() {
  const step = target.value
  if (!step) return
  const latest = props.plan.steps.find(item => item.nodeId === step.nodeId)
  if (!latest || latest.turn !== step.turn || latest.status !== step.status) {
    error.value = '任务已变化，请关闭窗口后重新选择。'
    return
  }
  void submit({ action: 'resume', nodeId: step.nodeId, model: model.value, input: input.value })
}

function stop(nodeId?: string) {
  const run = props.run
  askConfirm({
    title: nodeId ? '停止任务' : '停止整个编排',
    message: '将中断受管对话并阻止依赖任务继续。不会撤销文件修改或删除原生会话。',
    confirmText: '停止',
    action: () => submit({ action: 'stop', nodeId }, run)
  })
}
</script>
