<template>
  <template v-if="pending">
    <span class="max-w-full truncate text-xs text-warning" role="status">待核对：{{ pending.graph.name }}</span>
    <UiButton
      size="small"
      color="warning"
      prepend-icon="mdi-refresh"
      :loading="busy"
      :disabled="disabled"
      @click="reconcile"
      >核对启动结果</UiButton
    >
    <UiButton v-if="notFound" size="small" variant="outlined" :disabled="busy || disabled" @click="send(pending)"
      >重发原启动请求</UiButton
    >
  </template>
  <UiButton
    v-else
    size="small"
    color="primary"
    prepend-icon="mdi-play-circle"
    :loading="busy"
    :disabled="disabled"
    @click="prepare"
    >启动编排</UiButton
  >
  <AppDialog
    v-model="open"
    title="启动参数"
    description="参数仅用于本次运行，不会修改已保存的画布。"
    :confirm="{ text: '启动编排', loading: busy, disabled: !fields.every(validParameter) }"
    @confirm="start"
  >
    <div class="space-y-3">
      <template v-for="field in fields" :key="field.name">
        <UiTextarea v-if="field.kind === 'text'" v-model="field.value" :label="field.name" required />
        <UiSelect
          v-else-if="field.kind === 'boolean'"
          :model-value="field.value"
          :label="field.name"
          :items="choices"
          @update:model-value="field.value = $event ?? ''"
        />
        <UiInput
          v-else
          v-model="field.value"
          :type="field.kind === 'number' ? 'number' : 'text'"
          :label="field.name"
          :placeholder="hints[field.kind]"
          required
        />
      </template>
    </div>
  </AppDialog>
</template>

<script setup lang="ts">
import { ref, shallowRef, watch, onScopeDispose } from 'vue'
import { createRequestId, matchesManagedRun } from '@/features/agentflow/utils/graph'
import { agentFlowApi } from '@/api/agent-flow'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { resolveParameters, validParameter, type Parameter } from '@/features/agentflow/utils/parameters'
import type { AgentFlowInput, AgentRun } from '@/types/agent-flow'

const props = defineProps<{ draft: () => AgentFlowInput; flowId: string; disabled: boolean }>()
const emit = defineEmits<{ launched: [run: AgentRun]; busy: [value: boolean]; unconfirmed: [value: boolean] }>()
const { showToast } = useToast()
const busy = ref(false)
const open = ref(false)
const fields = ref<Parameter[]>([])
type LaunchRequest = { id: string; flowId: string; graph: AgentFlowInput }
const pending = shallowRef<LaunchRequest>()
const notFound = ref(false)
let disposed = false
watch(busy, value => emit('busy', value), { flush: 'sync' })
watch(pending, value => emit('unconfirmed', !!value), { flush: 'sync' })
onScopeDispose(() => {
  disposed = true
})
const choices = [
  { title: '是', value: 'true' },
  { title: '否', value: 'false' }
]
const hints = { number: '请输入数字', path: '请输入网关电脑上的路径', model: '请输入模型 ID' }

function prepare() {
  try {
    const graph = props.draft()
    if (!graph.name) throw new Error('请填写编排名称')
    fields.value = resolveParameters(graph).fields
    if (fields.value.length) open.value = true
    else void start()
  } catch (error) {
    showToast(apiErrorText(error), 'error')
  }
}

function confirmLaunch(request: LaunchRequest, run: AgentRun) {
  if (!matchesManagedRun(run, `web-${request.id}`) || run.source !== 'web' || (run.flowId ?? '') !== request.flowId) {
    throw new Error('未收到本次启动的完整运行记录')
  }
  pending.value = undefined
  open.value = false
  emit('launched', run)
}

async function reconcile() {
  if (busy.value || !pending.value) return
  const request = pending.value
  busy.value = true
  try {
    notFound.value = false
    const result = await agentFlowApi.getRun(`web-${request.id}`)
    if (disposed) return
    confirmLaunch(request, result.run)
  } catch (error) {
    if (disposed) return
    if (error instanceof ApiError && error.status === 404) {
      notFound.value = true
      showToast('暂未查到运行，可稍后核对或重发原请求。重发不包含后续编辑。', 'warning')
    } else showToast(apiErrorText(error), 'error')
  } finally {
    busy.value = false
  }
}

function start() {
  if (busy.value || props.disabled || pending.value || !fields.value.every(validParameter)) return
  try {
    const { snapshot, fields: resolved } = resolveParameters(props.draft(), fields.value)
    if (!resolved.every(validParameter)) throw new Error('请重新填写启动参数')
    void send({ id: createRequestId(), flowId: props.flowId, graph: snapshot })
  } catch (error) {
    showToast(apiErrorText(error), 'error')
  }
}

async function send(request: LaunchRequest) {
  if (busy.value) return
  busy.value = true
  notFound.value = false
  try {
    const result = await agentFlowApi.launch(request.id, request.flowId, request.graph)
    if (disposed) return
    confirmLaunch(request, result.run)
  } catch (error) {
    if (disposed) return
    if (
      error instanceof ApiError &&
      !error.committed &&
      error.status >= 400 &&
      error.status < 500 &&
      error.status !== 408
    ) {
      pending.value = undefined
      showToast(apiErrorText(error), 'error')
    } else {
      pending.value = request
      open.value = false
      showToast(`启动结果未确认，请先核对运行记录。${apiErrorText(error)}`, 'warning')
    }
  } finally {
    busy.value = false
  }
}
</script>
