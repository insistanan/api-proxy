<template>
  <AppDialog
    :model-value="isOpen"
    :title="`${API_TAB_LABELS[apiType]} 快捷测试`"
    size="lg"
    @update:model-value="
      value => {
        if (!value) close()
      }
    "
  >
    <template #header-actions>
      <span
        v-if="channel"
        class="max-w-36 truncate rounded-badge bg-muted px-2.5 py-1 text-xs text-muted-foreground sm:max-w-72"
        :title="channel.name"
      >
        {{ channel.name }}
      </span>
    </template>

    <div class="space-y-5">
      <p class="text-xs text-muted-foreground">
        关闭后任务继续运行。重新打开可查看最近一次结果，停止仅作用于当前任务。
      </p>
      <div
        v-if="availableModes.length > 1"
        class="grid grid-cols-2 gap-1 rounded-control bg-muted/70 p-1 sm:grid-flow-col sm:auto-cols-fr sm:grid-cols-none"
        role="group"
        aria-label="测试方式"
      >
        <button
          v-for="mode in availableModes"
          :key="mode.value"
          type="button"
          class="flex min-h-10 items-center justify-center gap-2 rounded-control px-3 text-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
          :class="
            testMode === mode.value ? 'bg-card text-primary shadow-sm' : 'text-muted-foreground hover:text-foreground'
          "
          :aria-pressed="testMode === mode.value"
          :disabled="modalBusy"
          @click="testMode = mode.value"
        >
          <UiIcon :icon="mode.icon" :size="17" />
          {{ mode.label }}
        </button>
      </div>

      <div class="grid gap-4" :class="showThinking ? 'sm:grid-cols-[minmax(0,1fr)_12rem]' : ''">
        <UiSelect
          v-model="selectedModel"
          searchable
          creatable
          :items="modelOptions"
          item-title="title"
          item-value="value"
          :return-object="false"
          :label="isSpecialTest ? '上游模型' : '模型'"
          placeholder="选择或输入模型名称"
          prepend-inner-icon="mdi-robot-outline"
          :disabled="modalBusy"
          :loading="isLoadingModels"
          clearable
        >
          <template #no-data>
            <div class="p-4 text-center text-sm text-muted-foreground">
              <template v-if="isLoadingModels">正在获取模型列表…</template>
              <template v-else>可直接输入模型名称</template>
            </div>
          </template>
        </UiSelect>
        <UiSelect
          v-if="showThinking"
          v-model="selectedThinking"
          :items="thinkingOptions"
          label="思考档位"
          prepend-inner-icon="mdi-brain"
          :disabled="modalBusy"
        />
      </div>

      <UiAlert v-if="modelLoadError" type="warning">
        <span class="min-w-0 flex-1 break-words leading-6">{{ modelLoadError }}</span>
        <UiButton
          size="x-small"
          variant="text"
          color="warning"
          :loading="isLoadingModels"
          :disabled="modalBusy"
          @click="loadModels"
          >重新获取</UiButton
        >
      </UiAlert>

      <ModelFingerprintPanel
        v-if="isOpen && testMode === 'fingerprint' && channel"
        :key="channel.id"
        :channel="channel"
        :model="selectedModel"
        :effort="selectedThinking"
        @busy="fingerprintBusy = $event"
        @target="restoreTarget"
        @background="close"
      />

      <CandyReasoningPanel
        v-else-if="isOpen && testMode === 'reasoning' && channel"
        :key="channel.id"
        :channel="channel"
        :api-type="apiType"
        :model="selectedModel"
        :effort="selectedThinking"
        @busy="reasoningBusy = $event"
        @background="close"
        @target="restoreTarget"
      />

      <CapabilityProbePanel
        v-else-if="isOpen && testMode === 'capabilities' && channel"
        :key="`${channel.id}:${apiType}`"
        :channel="channel"
        :api-type="apiType"
        :model="selectedModel"
        :effort="selectedThinking"
        @busy="capabilityBusy = $event"
        @background="close"
        @target="restoreTarget"
      />

      <template v-else>
        <UiTextarea
          v-model="testMessage"
          :label="inputLabel"
          rows="3"
          :disabled="isSending"
          :placeholder="inputPlaceholder"
        />
        <p v-if="isSpecialTest" class="text-xs text-muted-foreground">{{ inputHint }}</p>
        <template v-if="apiType === 'decisions'">
          <UiTextarea v-model="decisionQuestion" label="决策问题" rows="2" :disabled="isSending" />
          <UiTextarea v-model="decisionOptions" label="选项与判断标准（JSON 对象）" rows="4" :disabled="isSending" />
        </template>
        <section
          v-if="responseText || specialResult || responseError || isSending"
          class="overflow-hidden rounded-card border border-border"
          aria-label="响应结果"
        >
          <header class="flex items-center justify-between gap-3 border-b border-border bg-muted/40 px-4 py-3">
            <span class="min-w-0 break-all text-sm font-medium"
              >响应结果 · {{ messageJobs.task.value?.plan.model || selectedModel }}</span
            >
            <span
              class="text-xs"
              :class="responseError ? 'text-destructive' : isSending ? 'text-primary' : 'text-success'"
              role="status"
              >{{ responseStatus }}</span
            >
          </header>
          <TestTelemetry v-if="telemetry" :value="telemetry" class="border-b border-border px-4 py-3" />
          <div class="max-h-80 overflow-y-auto p-4">
            <UiAlert v-if="responseError" type="error">
              <span class="min-w-0 whitespace-pre-wrap break-words">{{ responseError }}</span>
            </UiAlert>
            <SpecialTestResultView v-else-if="specialResult" :result="specialResult" />
            <div
              v-else-if="isSending && !responseText"
              class="flex items-center justify-center gap-3 py-6 text-sm text-muted-foreground"
            >
              <UiSpinner size="20" />{{
                apiType === 'images'
                  ? '正在生成图片…'
                  : apiType === 'embeddings'
                    ? '正在计算向量…'
                    : apiType === 'decisions'
                      ? '正在执行决策…'
                      : '等待模型回答…'
              }}
            </div>
            <div v-else class="whitespace-pre-wrap break-words text-sm leading-7">{{ responseText }}</div>
          </div>
        </section>
      </template>
    </div>
    <template v-if="testMode === 'message'" #actions>
      <UiButton v-if="messageJobs.running.value" variant="outlined" @click="messageJobs.stop">停止</UiButton>
      <UiButton v-if="isSending" variant="tonal" @click="close">后台运行</UiButton>
      <UiButton
        v-if="!isSpecialTest"
        variant="outlined"
        prepend-icon="mdi-speedometer"
        :disabled="!channel?.id || !selectedModel?.trim() || isSending"
        @click="sendSpeedTest"
        >延迟与速度</UiButton
      >
      <UiButton color="primary" prepend-icon="mdi-send" :disabled="!canSend" :loading="isSending" @click="sendTest()"
        >发送测试</UiButton
      >
    </template>
  </AppDialog>
</template>
<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { ref, computed, watch, onUnmounted } from 'vue'
import SpecialTestResultView from '@/features/channels/components/dashboard/SpecialTestResult.vue'
import {
  specialTestDefaults,
  defaultDecisionQuestion,
  defaultDecisionCriteria,
  parseSpecialTestResult,
  type SpecialTestResult
} from '@/features/channels/services/channel-special-test'
import type { Channel } from '@/types'
import { prepareQuickTestInput } from '@/features/channels/services/quick-tests'
import { useQuickTestTask } from '@/features/channels/composables/useQuickTestTask'
import { channelsApi } from '@/features/channels/services/channels'

import { API_TAB_LABELS, type ApiTab } from '@/features/channels/services/channel-api'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ModelFingerprintPanel from '@/features/channels/components/dashboard/ModelFingerprintPanel.vue'
import CandyReasoningPanel from '@/features/channels/components/dashboard/CandyReasoningPanel.vue'
import CapabilityProbePanel from '@/features/channels/components/dashboard/CapabilityProbePanel.vue'
import TestTelemetry from '@/features/channels/components/dashboard/TestTelemetry.vue'
import type { TestTelemetry as Telemetry } from '@/features/channels/services/channel-probe'

const props = defineProps<{
  modelValue: boolean
  channel: Channel | null
  apiType: ApiTab
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
}>()

const isOpen = computed({
  get: () => props.modelValue,
  set: value => emit('update:modelValue', value)
})

const modelOptions = ref<Array<{ title: string; value: string }>>([])
const testModes = [
  { value: 'message', label: '消息测试', icon: 'mdi-chat-outline' },
  { value: 'capabilities', label: '能力测试', icon: 'mdi-test-tube' },
  { value: 'fingerprint', label: '模型指纹', icon: 'mdi-chart-box-outline' },
  { value: 'reasoning', label: '糖果推理', icon: 'mdi-puzzle-outline' }
] as const
const testMode = ref<'message' | 'capabilities' | 'fingerprint' | 'reasoning'>('message')
const fingerprintBusy = ref(false)
const reasoningBusy = ref(false)
const capabilityBusy = ref(false)
const CHAT_TEST_PROTOCOLS = ['messages', 'responses', 'chat', 'gemini']
const supportsFingerprint = computed(
  () => !props.channel?.builtinProvider && CHAT_TEST_PROTOCOLS.includes(props.apiType)
)
// 推理题只需要对话入口；内置渠道也能向指定渠道发题。
const showReasoning = computed(() => CHAT_TEST_PROTOCOLS.includes(props.apiType))
// 对话测试共用思考档位，包括内置渠道。
const showThinking = computed(() => supportsFingerprint.value || showReasoning.value)
const availableModes = computed(() =>
  testModes.filter(
    mode => mode.value === 'message' || (mode.value === 'fingerprint' ? supportsFingerprint.value : showReasoning.value)
  )
)
const selectedModel = ref<string | null>(null)
const isLoadingModels = ref(false)
const modelLoadError = ref('')
const selectedThinking = ref('')
const defaultMessage = () =>
  props.apiType in specialTestDefaults
    ? specialTestDefaults[props.apiType as keyof typeof specialTestDefaults]
    : '请用一句完整的话说明你当前能完成什么任务。'
const testMessage = ref<string>(defaultMessage())
const decisionQuestion = ref(defaultDecisionQuestion)
const decisionOptions = ref(defaultDecisionCriteria)
const specialResult = ref<SpecialTestResult | null>(null)
const isSpecialTest = computed(() => ['images', 'embeddings', 'decisions'].includes(props.apiType))
const inputLabel = computed(() =>
  props.apiType === 'images'
    ? '生图提示词'
    : props.apiType === 'embeddings'
      ? '待向量化文本（每行一条）'
      : props.apiType === 'decisions'
        ? '决策输入 state（JSON 对象）'
        : '测试消息'
)
const inputPlaceholder = computed(() =>
  props.apiType === 'images'
    ? '描述要生成的画面…'
    : props.apiType === 'embeddings'
      ? '输入一条或多条文本…'
      : props.apiType === 'decisions'
        ? '{ "message": "待判断的内容" }'
        : '输入测试消息…'
)
const inputHint = computed(() =>
  props.apiType === 'images'
    ? '生成一张图片，完成后可直接预览并点击放大。'
    : props.apiType === 'embeddings'
      ? '每行生成一条浮点向量，展示维度、分量与前两条文本的余弦相似度。'
      : '使用 state 与具名 questions 发送原生选择题，返回所选标签。'
)
const responseText = ref('')
const responseError = ref<string | null>(null)
const telemetry = ref<Telemetry | null>(null)
let modelLoadRequestId = 0
const messageJobs = useQuickTestTask(
  () => props.channel?.id,
  () => props.apiType,
  'message',
  () => isOpen.value && testMode.value === 'message'
)
const isSending = computed(() => messageJobs.busy.value)
const responseStatus = computed(() => {
  const task = messageJobs.task.value
  if (task?.status === 'cancelled') return '已停止'
  if (task?.status === 'interrupted') return '已中断'
  if (responseError.value || task?.status === 'failed') return '请求失败'
  return isSending.value ? '执行中…' : '已完成'
})
let restoredTaskId = ''
watch([messageJobs.task, messageJobs.error], ([task, error]) => {
  responseError.value = error || task?.error || null
  if (!task) {
    specialResult.value = null
    telemetry.value = null
    responseText.value = ''
    return
  }
  const input = task.plan.inputs[0]
  const view = input?.view as { message: string; decisionQuestion: string; decisionCriteria: string } | undefined
  if (task.id !== restoredTaskId || selectedModel.value !== task.plan.model) {
    restoredTaskId = task.id
    selectedModel.value = task.plan.model
    selectedThinking.value = input?.effort ?? ''
    if (view) {
      testMessage.value = view.message
      decisionQuestion.value = view.decisionQuestion
      decisionOptions.value = view.decisionCriteria
    }
  }
  const result = task.results[0]
  responseText.value = result?.text ?? ''
  telemetry.value = result?.status === 'running' ? null : (result?.telemetry ?? null)
  if (result?.status === 'error' || result?.status === 'cancelled') responseError.value = result.detail
  specialResult.value = null
  if (result?.raw) {
    try {
      specialResult.value = parseSpecialTestResult(task.plan.protocol, result.raw, view)
    } catch (cause) {
      responseError.value = cause instanceof Error ? cause.message : String(cause)
    }
  }
})

const thinkingOptions = computed(() => [
  { title: '使用模型默认值', value: '' },
  { title: '关闭思考（none）', value: 'none' },
  { title: 'low', value: 'low' },
  { title: 'high', value: 'high' },
  { title: 'xhigh', value: 'xhigh' },
  { title: 'max', value: 'max' }
])

const canSend = computed(() => {
  return !!(props.channel?.id && selectedModel.value?.trim() && testMessage.value.trim() && !isSending.value)
})
const modalBusy = computed(
  () => isSending.value || fingerprintBusy.value || reasoningBusy.value || capabilityBusy.value
)

const close = () => {
  modelLoadRequestId++
  isOpen.value = false
}

function restoreTarget(target: { model: string; effort: string }) {
  selectedModel.value = target.model
  selectedThinking.value = target.effort
}

function mappedModels(channel: Channel) {
  return Object.entries(channel.modelMapping || {}).flatMap(([source, targets]) =>
    targets.filter(target => !channel.modelMappingChannels?.[source]?.[target])
  )
}

const loadModels = async () => {
  const channel = props.channel
  const requestId = ++modelLoadRequestId
  if (!channel) return

  const baseUrls = (channel.baseUrls?.length ? channel.baseUrls : [channel.baseUrl]).filter(
    url => url.trim() && !channel.disabledBaseUrls?.includes(url)
  )
  const keys = channel.apiKeys.filter(key => !channel.disabledApiKeys?.includes(key))
  const baseUrl = baseUrls[0] || ''
  if (!keys.length && !channel.builtinProvider) {
    modelLoadError.value = '没有启用的 API 密钥，请先在渠道设置中启用。'
    return
  }
  if (!baseUrl) {
    modelLoadError.value = '渠道未配置有效的上游地址，无法获取模型列表。'
    return
  }

  isLoadingModels.value = true
  modelLoadError.value = ''

  try {
    const response = await channelsApi.discoverUpstreamModels({
      baseUrl,
      baseUrls,
      apiKey: keys[0] || '',
      serviceType: channel.serviceType,
      channelType: props.apiType,
      clientIdentityMode: channel.clientIdentityMode,
      insecureSkipVerify: channel.insecureSkipVerify,
      proxyMode: channel.proxyMode,
      proxyUrl: channel.proxyUrl
    })
    if (requestId !== modelLoadRequestId) return

    const defaultModel = channel.defaultModel?.trim() || ''
    const discoveredModels = response.data.map(item => item.id?.trim()).filter((model): model is string => !!model)
    const models = Array.from(new Set([defaultModel, ...mappedModels(channel), ...discoveredModels].filter(Boolean)))

    modelOptions.value = models.map(model => ({ title: model, value: model }))
    if (!selectedModel.value && models.length > 0) {
      selectedModel.value = models[0]
    }
    if (discoveredModels.length === 0) {
      modelLoadError.value = '上游未返回可用模型，请直接输入模型名称。'
    }
  } catch (error) {
    if (requestId !== modelLoadRequestId) return
    const message = error instanceof Error ? error.message : '未知错误'
    modelLoadError.value = `获取模型列表失败：${message}。仍可直接输入模型名称。`
  } finally {
    if (requestId === modelLoadRequestId) {
      isLoadingModels.value = false
    }
  }
}

const sendTest = async (kind: 'message' | 'speed' = 'message') => {
  if (!canSend.value || !props.channel || !selectedModel.value) return
  responseText.value = ''
  specialResult.value = null
  responseError.value = null
  telemetry.value = null
  try {
    const input = prepareQuickTestInput(props.apiType, selectedModel.value, testMessage.value.trim(), {
      kind,
      effort: selectedThinking.value,
      decisionQuestion: decisionQuestion.value,
      decisionCriteria: decisionOptions.value,
      view: {
        message: testMessage.value,
        decisionQuestion: decisionQuestion.value,
        decisionCriteria: decisionOptions.value
      }
    })
    await messageJobs.start(selectedModel.value, [input])
  } catch (cause) {
    responseError.value = cause instanceof Error ? cause.message : String(cause)
  }
}

function sendSpeedTest() {
  // 使用足够长的输出，避免单句回答只落在一个流事件中而无法测量生成速度。
  testMessage.value = '请从 1 数到 200，按顺序输出每个整数，以空格分隔，不要省略、解释或使用代码块。'
  void sendTest('speed')
}

// 监听弹窗打开或渠道切换，自动加载对应渠道的模型。
watch(
  [() => props.modelValue, () => props.channel?.id, () => props.apiType],
  ([newVal, channelId], [, previousChannelId]) => {
    restoredTaskId = ''
    specialResult.value = null
    telemetry.value = null
    if (newVal && props.channel) {
      // 只重置当前渠道不再支持的测试方式，保留同渠道切换协议前的选择。
      if (channelId !== previousChannelId || !availableModes.value.some(mode => mode.value === testMode.value))
        testMode.value = 'message'
      fingerprintBusy.value = false
      reasoningBusy.value = false
      capabilityBusy.value = false
      // 重置状态
      modelLoadRequestId++
      responseText.value = ''
      responseError.value = null
      testMessage.value = defaultMessage()
      decisionQuestion.value = defaultDecisionQuestion
      decisionOptions.value = defaultDecisionCriteria
      const channel = props.channel
      const configuredModels = [channel.defaultModel, ...mappedModels(channel)].filter(
        (model): model is string => !!model?.trim()
      )
      selectedModel.value = configuredModels[0] || null
      modelOptions.value = [...new Set(configuredModels)].map(model => ({ title: model, value: model }))
      selectedThinking.value = ''
      modelLoadError.value = ''
      void loadModels()
    } else {
      modelLoadRequestId++
      isLoadingModels.value = false
    }
  }
)
onUnmounted(() => {
  modelLoadRequestId++
})
</script>
