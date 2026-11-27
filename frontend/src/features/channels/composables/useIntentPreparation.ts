// 意图样本准备任务：轮询后台准备状态，完成时只合并依赖字段并保留分组草稿。
import { computed, ref, type ComputedRef, type Ref } from 'vue'
import { apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import { intentApi, type IntentConfig, type IntentPreparation, type IntentProtocol } from '@/features/channels/services/intent'

const preparationPhases: Record<string, string> = {
  queued: '任务已排队',
  preparing_model: '正在下载、启动并预热模型',
  preparing_samples: '正在准备意图样本',
  indexing: '正在构建意图索引'
}

export function useIntentPreparation(
  draft: Ref<IntentConfig | undefined>,
  protocol: () => IntentProtocol,
  deps: {
    error: Ref<string>
    report: (cause: unknown) => void
    vectorReason: ComputedRef<string>
    indexing: Ref<boolean>
    checkVector: (refreshChannels?: boolean) => Promise<void>
    checkIndex: () => Promise<void>
    evaluationDatasets: Ref<string[]>
    datasetRefresh: Ref<number>
  }
) {
  const { showToast } = useToast()
  const { error, report, vectorReason, indexing, checkVector, checkIndex, evaluationDatasets, datasetRefresh } = deps
  const preparation = ref<IntentPreparation>()
  const appliedPreparation = ref('')
  const activePreparation = ref('')
  const preparing = computed(() => !!preparation.value?.running)
  const preparationTitle = computed(() => preparationPhases[preparation.value?.phase ?? ''] ?? '正在准备')
  let refreshingPreparation = false
  async function refreshPreparation() {
    if (refreshingPreparation) return
    refreshingPreparation = true
    try {
      preparation.value = await intentApi.preparation()
      if (preparation.value.protocol === protocol() && preparation.value.running)
        activePreparation.value = preparation.value.id
      if (
        preparation.value.protocol === protocol() &&
        preparation.value.id === activePreparation.value &&
        !preparation.value.running
      ) {
        if (preparation.value.error) error.value = preparation.value.error
        else if (preparation.value.config && appliedPreparation.value !== preparation.value.id && draft.value)
          await applyPreparation()
      }
    } catch (cause) {
      error.value = apiErrorText(cause)
    } finally {
      refreshingPreparation = false
    }
  }
  async function applyPreparation() {
    const result = preparation.value
    if (!draft.value || !result?.config || result.protocol !== protocol() || result.running || result.error) return
    const source = result.config
    Object.assign(draft.value, {
      embeddingSource: source.embeddingSource,
      embeddingChannel: source.embeddingChannel,
      embeddingModel: source.embeddingModel,
      embeddingVersion: source.embeddingVersion,
      queryPrefix: source.queryPrefix,
      examplePrefix: source.examplePrefix,
      datasetIds: source.datasetIds
    })
    appliedPreparation.value = result.id
    evaluationDatasets.value = [...(source.datasetIds ?? [])]
    datasetRefresh.value++
    await checkVector()
    await checkIndex()
    showToast('模型和索引已准备好，请配置分组并保存启用', 'success')
  }
  async function cancelPreparation() {
    try {
      if (preparation.value?.id) preparation.value = await intentApi.cancelPreparation(preparation.value.id)
      await checkVector()
    } catch (cause) {
      report(cause)
    }
  }
  async function prepareSemanticIndex() {
    if (
      !draft.value ||
      indexing.value ||
      preparing.value ||
      (draft.value.embeddingSource === 'remote' && vectorReason.value)
    )
      return
    indexing.value = true
    error.value = ''
    try {
      preparation.value = await intentApi.prepare(protocol(), draft.value, !draft.value.datasetIds?.length)
      activePreparation.value = preparation.value.id
    } catch (cause) {
      report(cause)
    } finally {
      indexing.value = false
    }
  }
  function resetPreparation() {
    appliedPreparation.value = ''
    activePreparation.value = ''
  }
  return {
    preparation,
    appliedPreparation,
    preparing,
    preparationTitle,
    refreshPreparation,
    applyPreparation,
    cancelPreparation,
    prepareSemanticIndex,
    resetPreparation
  }
}
