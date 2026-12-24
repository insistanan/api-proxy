<template>
  <AppDialog
    :model-value="true"
    :title="`${title} · ${step.client} 会话`"
    description="完整本机会话 · 每 10 秒刷新"
    size="xl"
    :busy="busy || uploading"
    @update:model-value="emit('close')"
  >
    <template #header-actions>
      <UiBadge :color="status.color" :prepend-icon="status.icon">{{ status.label }}</UiBadge>
    </template>
    <HistoryReader v-if="session" :key="session.key" :session="session" embedded />
    <div
      v-else
      class="flex min-h-48 flex-col items-center justify-center gap-3 text-center text-sm text-muted-foreground"
      role="status"
    >
      <p>{{ lookupError || '正在查找本机会话…' }}</p>
      <code class="break-all">{{ step.sessionId }}</code>
      <UiButton v-if="lookupError" variant="outlined" size="small" :loading="loading" @click="resolve"
        >重新查找</UiButton
      >
    </div>
    <template #actions>
      <div class="w-full min-w-0 space-y-2 text-left text-sm">
        <p v-if="notice" role="status" class="text-muted-foreground">{{ notice }}</p>
        <UiAlert v-if="error || fileError" type="error">{{ error || fileError }}</UiAlert>
        <UiButton v-if="reloadRequired" size="small" :loading="busy" @click="emit('refresh')">重新读取运行</UiButton>
        <p v-if="step.queuedMessage" class="max-h-16 overflow-auto whitespace-pre-wrap break-all text-primary">
          待发送：{{ step.input }}{{ step.inputImages?.length ? `（${step.inputImages.length} 张图片）` : '' }}
        </p>
        <p v-if="step.decision" class="max-h-20 overflow-auto whitespace-pre-wrap font-medium">
          {{ step.decision.question }}
        </p>
        <template v-if="action || input || images.length">
          <textarea
            v-model="input"
            class="block max-h-40 min-h-14 w-full resize-y rounded-control border border-border bg-background px-3 py-2 focus:border-primary"
            rows="2"
            :aria-label="label"
            :placeholder="placeholder"
            :disabled="busy || reading"
            @keydown.ctrl.enter.prevent="send"
          ></textarea>
          <div class="flex flex-wrap items-center gap-2">
            <TaskImages v-model="images" :readonly="busy" @busy="uploading = $event" />
            <input
              ref="picker"
              type="file"
              class="hidden"
              accept="text/*,.md,.json,.csv,.log,.yaml,.yml"
              @change="attachText"
            />
            <UiButton
              size="x-small"
              variant="tonal"
              prepend-icon="mdi-paperclip"
              :disabled="busy || reading"
              @click="picker?.click()"
              >添加文本文件</UiButton
            >
            <span class="flex-1 text-xs text-muted-foreground">{{
              stale
                ? '任务已变化，请核对后再发送。'
                : action === 'message'
                  ? '当前轮正常结束后发送'
                  : 'Ctrl + Enter 发送'
            }}</span>
            <UiButton v-if="stale && action" size="small" variant="outlined" @click="bind">使用当前轮次</UiButton>
            <UiButton
              v-else
              color="primary"
              size="small"
              prepend-icon="mdi-send"
              :disabled="!canSend"
              :loading="busy"
              @click="send"
              >{{ label }}</UiButton
            >
          </div>
        </template>
        <p v-else class="text-xs text-muted-foreground">{{ inactiveReason }}</p>
      </div>
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, toRef, watch } from 'vue'
import { HISTORY_REFRESH_MS, localHistory } from '@/api/local-sessions'
import { HistoryReader } from '@/features/clients'
import TaskImages from '@/features/agentflow/components/TaskImages.vue'
import { runStatusMeta } from '@/features/agentflow/utils/graph'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import type { AgentControl, AgentStep } from '@/types/agent-flow'
import type { LocalSession } from '@/types/agent-history'

const props = defineProps<{
  title: string
  step: AgentStep
  locked: boolean
  busy: boolean
  notice: string
  error: string
  reloadRequired: boolean
  command: (action: 'message' | 'resume', step: AgentStep) => AgentControl
  eligible: (cmd: AgentControl) => boolean
  submit: (cmd: AgentControl) => Promise<boolean>
}>()
const emit = defineEmits<{ close: []; refresh: [] }>()
const auth = useAuthStore()
const session = ref<LocalSession>()
const loading = ref(false)
const lookupError = ref('')
const lookup = useLatestLoad(loading)
const status = computed(() => runStatusMeta(props.step.status))
const poll = useAutoRefresh(resolve, toRef(lookup.inFlight), HISTORY_REFRESH_MS)
function resolve() {
  const { client, sessionId, workspace } = props.step
  if (!sessionId || !auth.isAuthenticated) return
  return lookup.run(
    signal => localHistory.resolve(client, sessionId, workspace, signal),
    result => {
      session.value = result
      poll.stop()
    },
    cause => {
      lookupError.value = apiErrorText(cause)
    }
  )
}
onMounted(() => {
  poll.start()
  void resolve()
})
watch(
  () => auth.requestSignal,
  () => {
    poll.stop()
    lookup.invalidate()
    session.value = undefined
    emit('close')
  },
  { flush: 'sync' }
)

const draft = props.step.actions.includes('resume') && !props.step.queuedMessage ? props.step : undefined
const input = ref(draft?.input ?? '')
const images = ref<string[]>([...(draft?.inputImages ?? [])])
const uploading = ref(false)
const reading = ref(false)
const fileError = ref('')
const picker = ref<HTMLInputElement>()
const action = computed(() => {
  const { actions, sent } = props.step
  if (actions.includes('message')) return 'message'
  if (sent && actions.includes('resume')) return 'resume'
  return undefined
})
const label = computed(() =>
  props.step.decision ? '回答并继续' : action.value === 'message' ? '排队发送' : '发送并继续'
)
const placeholder = computed(() => (props.step.decision ? '输入回答…' : '向当前任务补充消息…'))
const inactiveReason = computed(() => {
  if (props.step.queuedMessage) return '消息已排队，请等待当前轮结束。'
  if (!props.step.actions.length) return '此任务只读，可复制接管命令在本机继续。'
  return '当前暂不可发送，请等待轮次确认或在运行监控中核对状态。'
})
const target = ref<AgentControl>()
function bind() {
  target.value = action.value && props.command(action.value, props.step)
}
bind()
watch([action, () => props.step.controlRevision], () => {
  if (!input.value && !images.value.length && !uploading.value && !reading.value) bind()
})
const stale = computed(() => !target.value || !props.eligible(target.value))
const canSend = computed(
  () => !!action.value && !stale.value && !props.locked && !uploading.value && !reading.value && !!input.value.trim()
)

async function attachText() {
  const file = picker.value?.files?.[0]
  if (!file || !picker.value) return
  picker.value.value = ''
  reading.value = true
  fileError.value = ''
  try {
    if (file.size > 65536) throw new Error('请选择 64 KiB 以内的文本文件。')
    const text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
    if (text.includes('\0')) throw new Error('请选择 UTF-8 文本文件。')
    input.value += `\n\n附件：${file.name}\n${text}`
  } catch (cause) {
    fileError.value = cause instanceof TypeError ? '请选择 UTF-8 文本文件。' : apiErrorText(cause)
  } finally {
    reading.value = false
  }
}
async function send() {
  if (!canSend.value || !target.value) return
  fileError.value = ''
  if (new TextEncoder().encode(input.value).length > 65536) {
    fileError.value = '消息与文本附件合计不能超过 64 KiB。'
    return
  }
  if (await props.submit({ ...target.value, input: input.value, images: [...images.value] })) {
    input.value = ''
    images.value = []
    bind()
  }
}
</script>
