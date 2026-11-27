// 意图索引状态检查与增量构建发布；请求计数避免迟到的检查结果回填。
import { ref, type ComputedRef, type Ref } from 'vue'
import { apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import { intentApi, type IntentConfig, type IntentProtocol } from '@/features/channels/services/intent'

export function useIntentIndex(
  draft: Ref<IntentConfig | undefined>,
  protocol: () => IntentProtocol,
  deps: {
    show: Ref<boolean>
    error: Ref<string>
    saving: Ref<boolean>
    usesEmbedding: ComputedRef<boolean>
    vectorReason: ComputedRef<string>
    report: (cause: unknown) => void
    datasetRefresh: Ref<number>
  }
) {
  const { showToast } = useToast()
  const { show, error, saving, usesEmbedding, vectorReason, report, datasetRefresh } = deps
  const indexError = ref('')
  const indexChecking = ref(false)
  const indexing = ref(false)
  let indexRequest = 0
  async function checkIndex() {
    const request = ++indexRequest
    if (!draft.value || !usesEmbedding.value || !show.value) {
      indexError.value = ''
      indexChecking.value = false
      return
    }
    if (!draft.value.datasetIds?.length) {
      indexError.value = '点击准备按钮即可采用内置意图样本并构建索引'
      indexChecking.value = false
      return
    }
    if (vectorReason.value) {
      indexError.value = ''
      indexChecking.value = false
      return
    }
    indexChecking.value = true
    try {
      await intentApi.indexStatus(protocol(), draft.value)
      if (request === indexRequest) indexError.value = ''
    } catch (cause) {
      if (request === indexRequest) indexError.value = apiErrorText(cause)
    } finally {
      if (request === indexRequest) indexChecking.value = false
    }
  }
  async function buildIndex() {
    if (!draft.value || indexing.value || saving.value || vectorReason.value) return
    indexing.value = true
    error.value = ''
    try {
      await intentApi.buildIndex(protocol(), draft.value)
      datasetRefresh.value++
      await checkIndex()
      showToast('数据集索引已构建并发布', 'success')
    } catch (cause) {
      report(cause)
    } finally {
      indexing.value = false
    }
  }
  return { indexError, indexChecking, indexing, checkIndex, buildIndex }
}
