// 独立样本路由评测：按当前草稿执行评测，快照比对避免迟到结果覆盖新草稿。
import { ref, type Ref } from 'vue'
import { intentApi, type IntentConfig, type IntentEvaluation, type IntentProtocol } from '@/features/channels/services/intent'

export function useIntentEvaluation(
  draft: Ref<IntentConfig | undefined>,
  protocol: () => IntentProtocol,
  deps: { error: Ref<string>; report: (cause: unknown) => void; validateGroups: () => boolean }
) {
  const { error, report, validateGroups } = deps
  const evaluationDatasets = ref<string[]>([])
  const evaluating = ref(false)
  const evaluation = ref<IntentEvaluation>()
  async function evaluateRouting() {
    if (!draft.value || !evaluationDatasets.value[0] || evaluating.value || !validateGroups()) return
    const target = protocol()
    const snapshot = JSON.stringify(draft.value)
    evaluating.value = true
    error.value = ''
    try {
      const result = await intentApi.evaluate(target, draft.value, evaluationDatasets.value[0])
      if (target === protocol() && snapshot === JSON.stringify(draft.value)) evaluation.value = result
    } catch (cause) {
      report(cause)
    } finally {
      evaluating.value = false
    }
  }
  return { evaluationDatasets, evaluating, evaluation, evaluateRouting }
}
