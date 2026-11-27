<template>
  <UiButton
    :variant="saved?.enabled ? 'tonal' : 'outlined'"
    :color="saved?.enabled ? 'primary' : undefined"
    :loading="loading"
    :aria-pressed="!!saved?.enabled"
    aria-label="配置当前协议的意图匹配"
    @click="open"
  >
    <UiIcon start size="18">mdi-server-network</UiIcon>
    意图匹配
    <span class="ml-2 text-xs" :title="runtimeStatus?.reason">{{
      saved
        ? saved.enabled
          ? runtimeStatus?.state === 'error'
            ? '异常'
            : runtimeStatus?.state === 'preparing'
              ? '准备中'
              : runtimeStatus?.state === 'ready'
                ? '就绪'
                : '检查中'
          : '关'
        : '未知'
    }}</span>
  </UiButton>
  <AppDialog v-model="show" :title="protocol + ' · 意图匹配'" size="lg" :busy="saving">
    <UiAlert v-if="error" type="error" variant="tonal" class="mb-5">{{ error }}</UiAlert>
    <UiAlert v-if="saved?.enabled && runtimeStatus?.state === 'error'" type="warning" variant="tonal" class="mb-4"
      >当前已保存配置运行异常：{{ runtimeStatus.reason }}</UiAlert
    >
    <UiAlert v-if="preparation?.running" type="info" variant="tonal" class="mb-4"
      >{{ preparationTitle }}。可关闭页面，后台任务会继续；准备完成后再保存启用。<span v-if="localStatus?.totalBytes"
        >本阶段已下载 {{ ((localStatus.downloadedBytes ?? 0) / 1024 / 1024).toFixed(1) }} /
        {{ (localStatus.totalBytes / 1024 / 1024).toFixed(1) }} MiB。</span
      ><UiButton size="small" variant="text" @click="cancelPreparation">取消准备</UiButton></UiAlert
    >
    <UiAlert
      v-else-if="preparation?.protocol === protocol && preparation.config && appliedPreparation !== preparation.id"
      type="info"
      variant="tonal"
      class="mb-4"
      >发现已完成的准备结果。<UiButton variant="text" size="small" @click="applyPreparation"
        >用于当前草稿</UiButton
      ></UiAlert
    >
    <UiForm v-if="draft" :disabled="saving || indexing || preparing" @submit.prevent>
      <div class="intent-layout">
        <div class="intent-enable">
          <span class="text-sm font-medium">意图分流</span>
          <UiSwitch
            v-model="draft.enabled"
            color="primary"
            aria-label="启用意图分流"
            :label="draft.enabled ? '保存后启用' : '保存后关闭'"
          />
        </div>
        <IntentModeSection
          v-model:draft="draft"
          v-model:simple-mode="simpleMode"
          :uses-embedding="usesEmbedding"
          :uses-assistant="usesAssistant"
          :uses-decisions="usesDecisions"
          :hybrid-combination="hybridCombination"
          :embedding-options="embeddingOptions"
          :classifier-options="classifierOptions"
          :local-status="localStatus"
          :local-busy="localBusy"
          :vector-reason="vectorReason"
          :embedding-profile="embeddingProfile"
          :dataset-refresh="datasetRefresh"
          :index-error="indexError"
          :saving="saving"
          :indexing="indexing"
          :preparing="preparing"
          @choose="chooseMode"
          @select-hybrid-combination="selectHybridCombination"
          @select-embedding-source="selectEmbeddingSource"
          @select-classifier="selectClassifier"
          @status="updateLocalStatus"
          @busy="localBusy = $event"
          @prepare="prepareSemanticIndex"
        />
        <section
          v-if="draft.strategy === 'auto'"
          ref="groupsSection"
          class="intent-stack"
          aria-labelledby="intent-step-groups"
        >
          <div class="intent-section-heading">
            <h3 id="intent-step-groups">分组能力</h3>
            <span class="text-xs text-muted-foreground">已配置 {{ configuredGroups }} / {{ pools.length }}</span>
          </div>
          <IntentGroupCapabilities
            v-model="groups"
            :pools="pools"
            :tasks="options.tasks ?? []"
            :disabled="saving || indexing || preparing"
            :use-feedback="!!draft.useFeedback"
            :allow-custom="simpleMode === 'custom'"
          />
          <p v-if="simpleMode === 'custom'" class="text-xs text-muted-foreground">
            自定义类别 ID
            使用英文、数字、下划线或连字符，并配置对应数据集样本或辅助模型类别；内置规则不会自动识别新类别。
          </p>
          <p v-if="!configuredGroups" class="text-sm text-warning">先为至少一个分组选择适合的任务，再启用分流。</p>
          <p v-for="notice in coverageNotices" :key="notice" class="text-xs text-muted-foreground">{{ notice }}</p>
        </section>
        <UiAccordion variant="accordion" class="intent-accordion">
          <IntentPreviewPanel
            v-model:preview-text="previewText"
            v-model:preview-model="previewModel"
            :previewing="previewing"
            :request-models="requestModels"
            :decision="decision"
            :tasks="options.tasks ?? []"
            :uses-models="usesEmbedding || usesAssistant"
            :vector-reason="vectorReason"
            :classifier-reason="classifierReason"
            :index-error="indexError"
            :index-checking="indexChecking"
            @preview="preview"
          />
          <IntentEvaluationPanel
            v-if="draft.strategy === 'auto'"
            v-model="evaluationDatasets"
            :evaluating="evaluating"
            :evaluation="evaluation"
            :dataset-refresh="datasetRefresh"
            :pools="pools"
            :tasks="options.tasks ?? []"
            :vector-reason="vectorReason"
            :classifier-reason="classifierReason"
            :index-error="indexError"
            :index-checking="indexChecking"
            :preparing="preparing"
            @evaluate="evaluateRouting"
          />
          <IntentAdvancedSettings
            v-model:draft="draft"
            v-model:embedding-profile="embeddingProfile"
            :simple-mode="simpleMode"
            :needs-classifier="needsClassifier"
            :pools="pools"
            :classifier-options="classifierOptions"
            :uses-decisions="usesDecisions"
            :uses-embedding="usesEmbedding"
            :indexing="indexing"
            :saving="saving"
            :vector-reason="vectorReason"
            @add-route="addRoute"
            @select-classifier="selectClassifier"
            @build-index="buildIndex"
          />
          <IntentEventsPanel
            v-model:expanded-events="expandedEvents"
            v-model:correction-tasks="correctionTasks"
            :events="events"
            :events-loading="eventsLoading"
            :feedback-busy="feedbackBusy"
            :correction-saved="correctionSaved"
            :correction-options="correctionOptions"
            :pools="pools"
            :tasks="options.tasks ?? []"
            @refresh="loadEvents"
            @feedback="feedback"
            @correct="correctTask"
          />
          <IntentHelpPanel />
        </UiAccordion>
      </div>
    </UiForm>
    <template #actions>
      <span
        v-if="vectorReason || classifierReason || indexError"
        class="text-xs text-destructive mr-auto"
        role="status"
        >{{ vectorReason || classifierReason || indexError }}</span
      >
      <UiButton :disabled="saving" @click="show = false">{{ preparing ? '关闭，后台继续' : '取消' }}</UiButton>
      <UiButton
        color="primary"
        variant="flat"
        :loading="saving"
        :disabled="
          !draft ||
          indexing ||
          localBusy ||
          preparing ||
          (draft.enabled &&
            (!!vectorReason ||
              !!classifierReason ||
              !!indexError ||
              indexChecking ||
              (draft.strategy === 'auto' && !configuredGroups)))
        "
        @click="save"
        >{{ draft?.enabled ? '保存并启用当前协议' : '保存当前协议' }}</UiButton
      >
    </template>
  </AppDialog>
  <IntentVectorGuideDialog
    v-if="simpleMode === 'custom'"
    v-model="vectorGuide"
    v-model:draft="draft"
    :embeddings="options.embeddings"
    :local-busy="localBusy"
    :local-status="localStatus"
    :vector-reason="vectorReason"
    @status="updateLocalStatus"
    @busy="localBusy = $event"
    @continue-local="continueWithLocalEmbedding"
    @continue-remote="continueWithRemoteEmbedding"
    @use-remote="useRemoteEmbedding"
    @select-embedding-channel="selectEmbeddingChannel"
  />
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import { useChannelStore } from '@/features/channels/stores/channel'
import { useIntentStore } from '@/features/channels/stores/intent'
import {
  intentApi,
  type IntentConfig,
  type IntentGroupCapability,
  type IntentOptions,
  type IntentProtocol,
  type IntentRuntimeStatus
} from '@/features/channels/services/intent'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import IntentGroupCapabilities from '@/features/channels/components/routing/IntentGroupCapabilities.vue'
import IntentModeSection from '@/features/channels/components/routing/IntentModeSection.vue'
import IntentPreviewPanel from '@/features/channels/components/routing/IntentPreviewPanel.vue'
import IntentEvaluationPanel from '@/features/channels/components/routing/IntentEvaluationPanel.vue'
import IntentAdvancedSettings from '@/features/channels/components/routing/IntentAdvancedSettings.vue'
import IntentEventsPanel from '@/features/channels/components/routing/IntentEventsPanel.vue'
import IntentHelpPanel from '@/features/channels/components/routing/IntentHelpPanel.vue'
import IntentVectorGuideDialog from '@/features/channels/components/routing/IntentVectorGuideDialog.vue'
import { useIntentEmbedding } from '@/features/channels/composables/useIntentEmbedding'
import { useIntentClassifier } from '@/features/channels/composables/useIntentClassifier'
import { useIntentRecognition } from '@/features/channels/composables/useIntentRecognition'
import { useIntentLabels } from '@/features/channels/composables/useIntentLabels'
import { useIntentIndex } from '@/features/channels/composables/useIntentIndex'
import { useIntentEvaluation } from '@/features/channels/composables/useIntentEvaluation'
import { useIntentPreparation } from '@/features/channels/composables/useIntentPreparation'
import { useIntentEvents } from '@/features/channels/composables/useIntentEvents'
import { useIntentPreview } from '@/features/channels/composables/useIntentPreview'

const props = defineProps<{ protocol: IntentProtocol }>()
const store = useIntentStore()
const channelStore = useChannelStore()
const { showToast } = useToast()
const show = ref(false)
const groupsSection = ref<HTMLElement>()
const vectorGuide = ref(false)
const datasetRefresh = ref(0)
const runtimeStatus = ref<IntentRuntimeStatus>()
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const draft = ref<IntentConfig>()
const options = ref<IntentOptions>({ classifiers: [], embeddings: [], tasks: [] })
const saved = computed(() => store.configs[props.protocol])
const pools = computed(() => channelStore.channelPoolsMap[props.protocol])

const embedding = useIntentEmbedding(draft, options)
const {
  localStatus,
  localBusy,
  embeddingOptions,
  embeddingProfile,
  checkVector,
  updateLocalStatus,
  useLocalEmbedding,
  selectEmbeddingSource,
  selectEmbeddingChannel,
  useRemoteEmbedding
} = embedding
const classifier = useIntentClassifier(draft, options)
const { usesDecisions, classifierOptions, selectClassifier, selectClassifierChannel } = classifier
const {
  simpleMode,
  usesEmbedding,
  usesAssistant,
  needsClassifier,
  hybridCombination,
  vectorReason,
  classifierReason,
  selectHybridCombination
} = useIntentRecognition(draft, options, embedding, classifier)
const { poolName } = useIntentLabels(pools, computed(() => options.value.tasks))
const { indexError, indexChecking, indexing, checkIndex, buildIndex } = useIntentIndex(
  draft,
  () => props.protocol,
  { show, error, saving, usesEmbedding, vectorReason, report, datasetRefresh }
)
const { evaluationDatasets, evaluating, evaluation, evaluateRouting } = useIntentEvaluation(
  draft,
  () => props.protocol,
  { error, report, validateGroups }
)
const {
  preparation,
  appliedPreparation,
  preparing,
  preparationTitle,
  refreshPreparation,
  applyPreparation,
  cancelPreparation,
  prepareSemanticIndex,
  resetPreparation
} = useIntentPreparation(draft, () => props.protocol, {
  error,
  report,
  vectorReason,
  indexing,
  checkVector,
  checkIndex,
  evaluationDatasets,
  datasetRefresh
})
const {
  events,
  expandedEvents,
  eventsLoading,
  feedbackBusy,
  correctionTasks,
  correctionSaved,
  correctionOptions,
  loadEvents,
  feedback,
  correctTask,
  resetEvents
} = useIntentEvents(() => props.protocol, { options, saved, report, datasetRefresh })
const groups = computed({
  get: () => orderGroups(draft.value?.groups ?? []),
  set: value => {
    if (draft.value) draft.value.groups = orderGroups(value)
  }
})
const { previewText, previewModel, previewing, decision, requestModels, preview } = useIntentPreview(
  draft,
  () => props.protocol,
  {
    show,
    error,
    groups,
    pools,
    validateGroups,
    vectorReason,
    classifierReason,
    indexError,
    indexChecking,
    report
  }
)
const configuredGroups = computed(() => groups.value.filter(group => group.tasks.length && group.tiers.length).length)
const coverageNotices = computed(() => {
  const notices: string[] = []
  const missing: string[] = []
  for (const task of options.value.tasks ?? []) {
    const matches = groups.value.filter(group => group.tasks.includes(task.id))
    if (!matches.length) missing.push(task.name)
    else if (matches.length > 1)
      notices.push(
        `${task.name}：多个分组参与，按难度筛选后${draft.value?.useFeedback ? '参考反馈和成本' : '按分组顺序选择'}。`
      )
  }
  if (missing.length) notices.push(`尚未覆盖：${missing.join('、')}；识别后按未命中设置处理。`)
  for (const group of groups.value) {
    if (options.value.groups?.[props.protocol]?.find(pool => pool.id === group.poolId)?.activeChannels === 0)
      notices.push(`${poolName(group.poolId)} 当前没有可用对话渠道，请先启用渠道。`)
  }
  return notices
})

function orderGroups(value: IntentGroupCapability[]) {
  const order = new Map(pools.value.map((pool, index) => [pool.id, index]))
  return [...value].sort(
    (a, b) => (order.get(a.poolId) ?? pools.value.length) - (order.get(b.poolId) ?? pools.value.length)
  )
}
function validateGroups() {
  if (draft.value?.strategy !== 'auto') return true
  if (draft.value.enabled && !configuredGroups.value) {
    error.value = '请先为至少一个分组选择适合的任务'
    return false
  }
  const incomplete = groups.value.find(group => !group.tasks.length || !group.tiers.length)
  if (!incomplete) return true
  error.value = `请为“${poolName(incomplete.poolId)}”同时选择任务和难度，或将两项清空。`
  groupsSection.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  return false
}
function report(cause: unknown) {
  error.value = apiErrorText(cause)
  if (
    show.value &&
    simpleMode.value === 'custom' &&
    cause instanceof ApiError &&
    cause.code === 'VECTOR_MODEL_REQUIRED'
  ) {
    vectorGuide.value = true
    void checkVector(true)
  }
}

async function load() {
  const protocol = props.protocol
  loading.value = true
  try {
    await store.load(protocol)
    await checkRuntime()
  } catch (cause) {
    if (protocol === props.protocol) report(cause)
  } finally {
    if (protocol === props.protocol) loading.value = false
  }
}
async function open() {
  draft.value = undefined
  resetPreparation()
  show.value = true
  vectorGuide.value = false
  error.value = ''
  decision.value = undefined
  const protocol = props.protocol
  try {
    const [config, choices] = await Promise.all([store.load(protocol), intentApi.options()])
    if (protocol !== props.protocol || !show.value) return
    const copy = JSON.parse(JSON.stringify(config)) as IntentConfig
    // 只为尚未设置的草稿推荐自动模式，不改动已保存的手动规则。
    if (
      !copy.enabled &&
      copy.strategy === 'regex' &&
      !copy.recognitionMode &&
      !copy.routes.length &&
      !copy.groups?.length &&
      copy.classifier === 'heuristic'
    ) {
      copy.strategy = 'auto'
      copy.recognitionMode = 'builtin'
      copy.hybridMatchers = []
      copy.classifier = 'heuristic'
    }
    copy.groups ??= []
    copy.taskMatcher ??= 'builtin'
    if (copy.classifier === 'systemone') copy.classifier = 'decisions'
    if (copy.strategy === 'auto' && !copy.recognitionMode) {
      if (copy.classifier === 'heuristic')
        copy.recognitionMode = copy.taskMatcher === 'semantic' ? 'semantic' : 'builtin'
      else if (copy.taskMatcher === 'builtin') {
        copy.recognitionMode = copy.classifier === 'hybrid' ? 'hybrid' : 'assistant'
        if (copy.classifier === 'hybrid') {
          copy.hybridMatchers = ['builtin', 'assistant']
          copy.classifier = 'llm'
        }
      }
    }
    draft.value = copy
    evaluationDatasets.value = [...(copy.datasetIds ?? [])]
    options.value = choices
    await checkVector()
    await refreshPreparation()
  } catch (cause) {
    if (protocol === props.protocol && show.value) report(cause)
  }
}
function chooseMode(mode: NonNullable<IntentConfig['recognitionMode']>) {
  if (saving.value || indexing.value || preparing.value || mode === simpleMode.value) return
  simpleMode.value = mode
  if (usesEmbedding.value && !draft.value?.embeddingModel && !draft.value?.embeddingChannel)
    selectEmbeddingSource('local')
}
function addRoute() {
  draft.value?.routes.push({
    id: 'task_' + Date.now(),
    poolId: '',
    description: '',
    patterns: [],
    examples: [],
    tier: 1,
    cost: 0
  })
}
async function save() {
  if (
    !draft.value ||
    saving.value ||
    indexing.value ||
    preparing.value ||
    (draft.value.enabled &&
      (vectorReason.value || classifierReason.value || indexError.value || indexChecking.value)) ||
    !validateGroups()
  )
    return
  saving.value = true
  error.value = ''
  try {
    await store.save(props.protocol, { ...draft.value, groups: groups.value })
    await checkRuntime()
    showToast(props.protocol + ' 意图匹配配置已保存', 'success')
    show.value = false
  } catch (cause) {
    report(cause)
  } finally {
    saving.value = false
  }
}
async function checkRuntime() {
  const protocol = props.protocol
  try {
    const status = await intentApi.status(protocol)
    if (props.protocol === protocol) runtimeStatus.value = status
  } catch (cause) {
    if (props.protocol === protocol) runtimeStatus.value = { state: 'error', reason: apiErrorText(cause) }
  }
}
async function continueWithLocalEmbedding() {
  useLocalEmbedding()
  vectorGuide.value = false
  await prepareSemanticIndex()
}
async function continueWithRemoteEmbedding() {
  if (!draft.value) return
  draft.value.embeddingSource = 'remote'
  vectorGuide.value = false
  await prepareSemanticIndex()
}

let statusTimer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  statusTimer = setInterval(() => {
    if (show.value && usesEmbedding.value) {
      void checkVector()
      void refreshPreparation()
    }
    if (saved.value?.enabled) void checkRuntime()
  }, 3000)
})
onUnmounted(() => {
  clearInterval(statusTimer)
})
watch(usesEmbedding, async needed => {
  if (!needed || !show.value) return
  await checkVector(true)
})
watch(show, visible => {
  if (!visible) vectorGuide.value = false
})
watch(vectorGuide, visible => {
  if (visible) void checkVector(true)
})
watch(
  () => props.protocol,
  () => {
    show.value = false
    draft.value = undefined
    runtimeStatus.value = undefined
    resetPreparation()
    resetEvents()
    void load()
  },
  { immediate: true }
)
watch(
  [draft, previewText, previewModel],
  () => {
    decision.value = undefined
    evaluation.value = undefined
  },
  { deep: true }
)
watch(
  [
    () => (draft.value ? embeddingProfile.value : undefined),
    () => draft.value?.datasetIds,
    usesEmbedding,
    vectorReason
  ],
  () => {
    void checkIndex()
  },
  { deep: true }
)
</script>

<style scoped>
@reference "@/styles/index.css";

.intent-layout {
  @apply grid min-w-0 gap-6;
}
.intent-stack {
  @apply grid min-w-0 gap-4;
}
.intent-enable {
  @apply flex flex-wrap items-center justify-between gap-3 rounded-control bg-muted/30 px-4 py-2;
}
.intent-section-heading {
  @apply flex flex-wrap items-center justify-between gap-3;
}
.intent-section-heading h3 {
  @apply text-sm font-semibold;
}
.intent-accordion :deep(.ui-accordion-item) {
  @apply rounded-control bg-transparent shadow-none;
}
@media (max-width: 550px) {
  .intent-layout {
    @apply gap-5;
  }
}
</style>
