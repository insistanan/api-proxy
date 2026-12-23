<template>
  <AppDialog
    :model-value="true"
    title="追加任务"
    :confirm="{ text: pending ? '核对后重试原请求' : '追加', loading: busy, disabled: !canSubmit }"
    @update:model-value="emit('close')"
    @confirm="save"
  >
    <div class="space-y-4">
      <UiSelect v-model="session" label="执行会话" :items="sessions" :disabled="busy || !!pending" required />
      <template v-if="session === NEW_SESSION">
        <UiSelect
          :model-value="client"
          label="客户端"
          :items="clients"
          :disabled="busy || !!pending"
          required
          @update:model-value="onClientChange"
        />
        <UiSelect
          :model-value="model"
          label="起始模型"
          :items="models"
          :disabled="busy || !!pending"
          searchable
          @update:model-value="onModelChange"
        />
        <UiSelect v-model="level" label="思考等级" :items="levels" :disabled="busy || !!pending" required />
      </template>
      <UiTextarea v-model="input" label="任务要求" :disabled="busy || !!pending" required />
      <fieldset class="space-y-1">
        <legend class="text-sm font-medium">前置任务</legend>
        <p class="text-xs text-muted-foreground">所选任务全部完成并交付后才会执行。同一会话仍按顺序执行。</p>
        <UiCheckbox
          v-for="task in tasks"
          :key="task.id"
          v-model="needs"
          :value="task.id"
          :label="task.title"
          :disabled="busy || !!pending || before.includes(task.id)"
        />
      </fieldset>
      <fieldset v-if="pendingTasks.length" class="space-y-1">
        <legend class="text-sm font-medium">以下任务等待本项完成</legend>
        <p class="text-xs text-muted-foreground">可将本项插在尚未派发的验收等任务之前；循环依赖不会提交。</p>
        <UiCheckbox
          v-for="task in pendingTasks"
          :key="task.id"
          v-model="before"
          :value="task.id"
          :label="task.title"
          :disabled="busy || !!pending || needs.includes(task.id)"
        />
      </fieldset>
      <UiAlert v-if="error || draftError" type="error">{{ error || draftError }}</UiAlert>
      <UiButton v-if="reloadRequired" variant="outlined" :loading="busy" @click="refresh">重新读取运行</UiButton>
      <UiAlert v-if="stale && !pending" type="warning">计划已更新，请关闭后重新追加。</UiAlert>
      <UiAlert v-if="pending" type="info"
        >保留了原追加请求。请先重新读取运行，确认是否已追加；不要另建同样的任务。</UiAlert
      >
    </div>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import { createRequestId, modelThinkingLevelOptions } from '@/features/agentflow/utils/graph'
import type { AgentAppendInput, AgentExecution, InstalledAgent } from '@/types/agent-flow'

const props = defineProps<{
  plan: AgentExecution
  agents: InstalledAgent[]
  busy: boolean
  error: string
  pending?: AgentAppendInput
  reloadRequired: boolean
  refresh: () => Promise<void>
  submit: (input: AgentAppendInput) => Promise<boolean>
}>()
const emit = defineEmits<{ close: [] }>()
const NEW_SESSION = '@new'
const pendingSession = props.pending?.sessions?.[0]
const revision = props.pending?.planRevision ?? props.plan.planRevision ?? 1
const session = ref(
  pendingSession ? NEW_SESSION : (props.pending?.tasks[0]?.session ?? props.plan.sessions[0]?.id ?? '')
)
const client = ref(pendingSession?.client ?? 'opencode')
const model = ref(pendingSession?.model ?? '')
const level = ref(pendingSession?.thinkingLevel ?? 'default')
const draftError = ref('')
const input = ref(props.pending?.tasks[0]?.input ?? '')
const needs = ref<string[]>([...(props.pending?.tasks[0]?.needs ?? [])])
const before = ref<string[]>(props.pending?.dependencies?.map(d => d.task) ?? [])
const stale = computed(() => revision !== (props.plan.planRevision ?? 1))
const sessions = computed(() => [
  ...props.plan.sessions.map(s => ({ title: `${s.id} · ${s.client}`, value: s.id })),
  { title: '新建会话', value: NEW_SESSION }
])
const clients = computed(() =>
  props.agents
    .filter(a => a.managed && a.installed && !a.skillError && !a.configError)
    .map(a => ({ title: a.displayName, value: a.id }))
)
const selectedAgent = computed(() => props.agents.find(a => a.id === client.value))
const choices = computed(() => selectedAgent.value?.models ?? [])
const models = computed(() => [
  { title: '客户端默认模型', value: '' },
  ...choices.value.map(m => ({ title: m.id, value: m.id }))
])
const levels = computed(() =>
  modelThinkingLevelOptions(
    choices.value.find(m => m.id === model.value),
    selectedAgent.value
  )
)
const tasks = computed(() =>
  props.plan.steps.map((s, index) => ({ id: s.nodeId, title: `${index + 1}. ${s.nodeId}`, step: s }))
)
const pendingTasks = computed(() =>
  tasks.value.filter(t => t.step.status === 'pending' && !t.step.sent && !t.step.turn)
)
const canSubmit = computed(
  () =>
    !props.busy &&
    !props.reloadRequired &&
    (!!props.pending ||
      (!stale.value &&
        !!input.value.trim() &&
        !!session.value &&
        (session.value !== NEW_SESSION ||
          (clients.value.some(c => c.value === client.value) && levels.value.some(l => l.value === level.value)))))
)

function onClientChange(value?: string) {
  client.value = value ?? ''
  model.value = ''
  level.value = 'default'
}

function onModelChange(value?: string) {
  model.value = value ?? ''
  level.value = 'default'
}

function buildRequest(): AgentAppendInput | undefined {
  const space = props.plan.sessions.find(s => s.id === session.value)?.workspace ?? props.plan.sessions[0]?.workspace
  if (!space) {
    draftError.value = '无法确定任务工作区，请重新读取运行。'
    return undefined
  }
  draftError.value = ''
  const taskId = `task-${createRequestId()}`
  const newSession = session.value === NEW_SESSION
  const sessionId = newSession ? `session-${createRequestId()}` : session.value
  return {
    id: createRequestId(),
    planRevision: revision,
    sessions: newSession
      ? [
          {
            id: sessionId,
            kind: 'new',
            client: client.value,
            workspace: space,
            model: model.value,
            thinkingLevel: level.value
          }
        ]
      : [],
    tasks: [
      {
        id: taskId,
        session: sessionId,
        input: input.value,
        needs: [...needs.value],
        ...(newSession ? { model: model.value, thinkingLevel: level.value } : {})
      }
    ],
    dependencies: before.value.map(task => ({ task, needs: [taskId] }))
  }
}

async function save() {
  if (!canSubmit.value) return
  const payload = props.pending ?? buildRequest()
  if (!payload) return
  if (await props.submit(payload)) emit('close')
}
</script>
