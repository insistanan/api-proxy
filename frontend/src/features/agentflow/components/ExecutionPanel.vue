<template>
  <section class="space-y-3" aria-label="运行控制">
    <div v-if="plan.actions.length || pendingAppend" class="flex flex-wrap items-center gap-2">
      <UiButton
        v-if="plan.actions.includes('pause')"
        size="small"
        variant="outlined"
        :disabled="locked"
        @click="submit(command('pause'))"
      >
        暂停全部
      </UiButton>
      <UiButton
        v-if="plan.actions.includes('resume')"
        size="small"
        color="primary"
        :disabled="locked"
        @click="submit(command('resume'))"
      >
        继续编排
      </UiButton>
      <UiButton
        v-if="plan.actions.includes('stop')"
        size="small"
        variant="text"
        color="error"
        :disabled="locked"
        @click="stop()"
      >
        停止全部
      </UiButton>
      <UiButton
        v-if="pendingAppend || (!run.completedAt && plan.control !== 'stop')"
        size="small"
        variant="outlined"
        :disabled="locked"
        @click="appending = true"
      >
        {{ pendingAppend ? '核对追加请求' : '追加任务' }}
      </UiButton>
    </div>
    <UiAlert v-if="plan.control === 'hold' && !run.completedAt" type="warning">
      网关已重启，后续调度已暂停。继续编排后，已暂停或中断的任务仍需单独继续。
    </UiAlert>
    <UiAlert v-if="plan.steps.some(step => step.status === 'unknown')" type="warning">
      部分轮次的执行结果尚未确认。可在原生客户端核对或继续原任务，请勿重复创建同一任务。
    </UiAlert>
    <p v-if="notice" role="status" class="text-sm text-muted-foreground">{{ notice }}</p>
    <UiAlert v-if="error && !editor" type="error">{{ error }}</UiAlert>
    <UiButton v-if="reloadRequired" size="small" variant="outlined" :loading="busy" @click="refresh"
      >重新读取运行</UiButton
    >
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
            <UiBadge v-if="group.tasks.some(item => item.task.step.decision)" color="warning" size="x-small"
              >待决策</UiBadge
            >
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
          @history="openHistory"
        >
          <div v-if="step.decision" class="space-y-2 rounded-control border border-warning/40 bg-warning/5 p-3">
            <UiBadge color="warning" prepend-icon="mdi-help-circle">决策请求</UiBadge>
            <p class="whitespace-pre-wrap font-medium">{{ step.decision.question }}</p>
            <div v-for="option in step.decision.options" :key="option.id" class="space-y-1">
              <UiButton
                variant="outlined"
                size="small"
                :disabled="locked || !step.actions.includes('resume')"
                @click="edit(step, 'answer', `${option.id}：${option.label}`)"
              >
                {{ option.id }} · {{ option.label }}{{ option.recommended ? '（推荐）' : '' }}
              </UiButton>
              <p v-if="option.reason" class="text-xs text-muted-foreground">{{ option.reason }}</p>
            </div>
            <p v-if="step.inFlight" class="text-xs">正在核对原生轮次，确认后可再操作。</p>
          </div>
          <p v-if="step.phase === 'queued'" class="text-xs text-muted-foreground">已入队，等待确认投递</p>
          <p v-if="step.requestedLevel" class="text-xs text-warning">待确认思考等级 {{ step.requestedLevel }}</p>
          <div v-if="step.actions.length" class="flex flex-wrap gap-2">
            <template v-if="step.actions.includes('resume')">
              <UiButton
                v-if="step.decision"
                size="small"
                color="primary"
                :disabled="locked"
                @click="edit(step, 'answer')"
                >回答并继续</UiButton
              >
              <UiButton v-else size="small" color="primary" :disabled="locked" @click="submit(command('resume', step))">
                {{ step.sent ? '继续' : '恢复派发' }}
              </UiButton>
              <UiButton
                v-if="step.sent && !step.decision"
                size="small"
                variant="outlined"
                :disabled="locked"
                @click="edit(step, 'instruction')"
                >补充指令</UiButton
              >
              <UiButton size="small" variant="outlined" :disabled="locked" @click="edit(step, 'model')">
                更换模型
              </UiButton>
            </template>
            <UiButton
              v-if="step.actions.includes('pause')"
              size="small"
              variant="outlined"
              :disabled="locked"
              @click="submit(command('pause', step))"
            >
              {{ step.intent === 'pause' ? '重试暂停' : '暂停任务' }}
            </UiButton>
            <UiButton
              v-if="step.actions.includes('check')"
              size="small"
              variant="outlined"
              :disabled="locked"
              @click="submit(command('check', step))"
              >核对轮次</UiButton
            >
            <UiButton
              v-if="step.actions.includes('stop')"
              color="error"
              size="small"
              variant="text"
              :disabled="locked"
              @click="stop(task)"
            >
              {{ step.intent === 'stop' ? '重试停止' : '停止任务' }}
            </UiButton>
          </div>
        </ExecutionTask>
      </div>
    </section>
    <AppDialog
      :model-value="!!editor"
      :title="editor?.step.decision ? '回答决策' : changeModel ? '确认本次派发' : '补充指令'"
      :confirm="{ text: editor?.step.sent ? '发送并继续' : '恢复派发', loading: busy, disabled: !canSubmit }"
      @update:model-value="editor = undefined"
      @confirm="resume"
    >
      <div v-if="editor" class="space-y-4 wrap-anywhere">
        <p class="text-sm">{{ editor.step.model }} · {{ editor.step.thinkingLevel }} · {{ editor.step.session }}</p>
        <p v-if="editor.step.decision" class="whitespace-pre-wrap">{{ editor.step.decision.question }}</p>
        <UiTextarea
          v-if="editor.step.sent"
          v-model="editor.input"
          :disabled="busy"
          :label="editor.step.decision ? '回答' : '补充指令'"
          :required="needsInput"
          :placeholder="needsInput ? '' : '留空发送「继续」'"
        />
        <template v-if="changeModel">
          <UiSelect
            label="本次模型"
            :items="models"
            :model-value="editor.model"
            searchable
            required
            :disabled="busy"
            @update:model-value="selectModel"
          />
          <UiSelect
            label="思考等级"
            :items="levels"
            :model-value="editor.level"
            required
            :disabled="busy || !editor.model"
            @update:model-value="selectLevel"
          />
          <UiAlert v-if="!models.length" type="warning">没有可确认的模型，请重新检测本机智能体。</UiAlert>
        </template>
        <UiAlert v-if="stale" type="warning">目标任务或控制权限已变化，请关闭窗口后重新选择。</UiAlert>
        <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      </div>
    </AppDialog>
    <TaskSessionDialog
      v-if="historyStep?.sessionId"
      :key="`${historyStep.nodeId}:${historyStep.sessionId}`"
      :step="historyStep"
      :title="historyTitle"
      :busy="busy"
      :locked="locked"
      :error="error"
      :notice="notice"
      :command="command"
      :eligible="eligible"
      :submit="submit"
      :reload-required="reloadRequired"
      @refresh="refresh"
      @close="historyNode = ''"
    />
    <AppendTasksDialog
      v-if="appending"
      :plan="plan"
      :agents="agents"
      :busy="busy"
      :error="error"
      :pending="pendingAppend"
      :reload-required="reloadRequired"
      :refresh="refresh"
      :submit="append"
      @close="appending = false"
    />
    <ConfirmDialog v-bind="dialog" />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import ExecutionTask from '@/features/agentflow/components/ExecutionTask.vue'
import TaskSessionDialog from '@/features/agentflow/components/TaskSessionDialog.vue'
import AppendTasksDialog from '@/features/agentflow/components/AppendTasksDialog.vue'
import { executionGroups, statusTone, type MonitorTask } from '@/features/agentflow/utils/execution'
import { modelThinkingLevelOptions } from '@/features/agentflow/utils/graph'
import { useRunControl } from '@/features/agentflow/composables/useRunControl'
import type { AgentStep, AgentRun, AgentControl, AgentExecution, InstalledAgent } from '@/types/agent-flow'

const props = defineProps<{
  run: AgentRun
  plan: AgentExecution
  agents: InstalledAgent[]
  live: boolean
  reload: (id: string) => Promise<void>
}>()
const { askConfirm, dialog } = useConfirm()
const closed = reactive(new Set<string>())
const groups = computed(() => executionGroups(props.plan.steps, props.run.graph?.nodes ?? [], props.plan.plan.tasks))
const { busy, locked, notice, error, reloadRequired, pendingAppend, command, eligible, submit, append, refresh } =
  useRunControl(props)
const appending = ref(false)
const historyNode = ref('')
const historyTitle = ref('')
const historyStep = computed(() => props.plan.steps.find(step => step.nodeId === historyNode.value))

function openHistory(task: MonitorTask) {
  historyNode.value = task.step.nodeId
  historyTitle.value = task.title
  notice.value = ''
  if (!reloadRequired.value) error.value = ''
}

type EditMode = 'answer' | 'instruction' | 'model'
const editor = ref<{
  step: AgentStep
  cmd: AgentControl
  mode: EditMode
  input: string
  model: string
  level: string
}>()
const drafts = new Map<string, string>()
const stale = computed(() => !!editor.value && !eligible(editor.value.cmd))
const changeModel = computed(() => editor.value?.mode === 'model')
const needsInput = computed(() => editor.value?.mode === 'instruction' || !!editor.value?.step.decision)
const choices = computed(() => props.agents.find(a => a.id === editor.value?.step.client && a.managed)?.models ?? [])
const models = computed(() => choices.value.map(m => ({ title: m.id, value: m.id })))
const levels = computed(() => {
  const model = choices.value.find(m => m.id === editor.value?.model)
  const agent = props.agents.find(a => a.id === editor.value?.step.client)
  return model ? modelThinkingLevelOptions(model, agent) : []
})
const canSubmit = computed(() => {
  const e = editor.value
  if (!e || locked.value || stale.value || (needsInput.value && !e.input.trim())) return false
  return !changeModel.value || levels.value.some(item => item.value === e.level)
})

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

function draftKey(step: AgentStep) {
  return JSON.stringify([step.nodeId, step.decisionId, step.turn])
}

watch(
  () => editor.value?.input,
  value => {
    if (editor.value && value !== undefined) drafts.set(draftKey(editor.value.step), value)
  },
  { flush: 'sync' }
)

function edit(step: AgentStep, mode: EditMode, reply?: string) {
  if (locked.value) return
  error.value = ''
  const input = reply ?? drafts.get(draftKey(step)) ?? (step.queuedMessage ? '' : step.input) ?? ''
  editor.value = { step, mode, cmd: command('resume', step), input, model: '', level: '' }
}

function selectModel(value: unknown) {
  if (!editor.value) return
  editor.value.model = typeof value === 'string' ? value : ''
  editor.value.level = ''
}

function selectLevel(value: unknown) {
  if (editor.value) editor.value.level = typeof value === 'string' ? value : ''
}

async function resume() {
  const e = editor.value
  if (!e || !canSubmit.value) return
  const cmd = { ...e.cmd }
  if (e.input.trim()) {
    cmd.input = e.input
    if (!e.step.queuedMessage) cmd.images = e.step.inputImages
  }
  if (changeModel.value) {
    cmd.model = e.model
    cmd.thinkingLevel = e.level
  }
  if ((await submit(cmd)) || reloadRequired.value) editor.value = undefined
}

function stop(task?: MonitorTask) {
  const cmd = command('stop', task?.step)
  const target = task ? `任务 ${task.number}「${task.title}」` : `编排「${props.run.title}」`
  askConfirm({
    title: `停止${target}`,
    message: '将阻止依赖任务继续。OpenCode 只能中断整个会话，请勿同时发送新消息。已修改的文件和原生会话会保留。',
    confirmText: '停止',
    action: async () => {
      await submit(cmd)
    }
  })
}
</script>
