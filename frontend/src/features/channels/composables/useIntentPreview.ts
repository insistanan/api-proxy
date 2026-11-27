// 测试匹配：按当前草稿预览路由决策；草稿、输入或渠道列表变化后丢弃旧结果。
import { computed, ref, type ComputedRef, type Ref } from 'vue'
import {
  intentApi,
  intentPreviewFailure,
  type IntentConfig,
  type IntentDecision,
  type IntentGroupCapability,
  type IntentProtocol
} from '@/features/channels/services/intent'
import type { ChannelPool } from '@/types/channel'

export function useIntentPreview(
  draft: Ref<IntentConfig | undefined>,
  protocol: () => IntentProtocol,
  deps: {
    show: Ref<boolean>
    error: Ref<string>
    groups: ComputedRef<IntentGroupCapability[]>
    pools: ComputedRef<ChannelPool[]>
    validateGroups: () => boolean
    vectorReason: ComputedRef<string>
    classifierReason: ComputedRef<string>
    indexError: Ref<string>
    indexChecking: Ref<boolean>
    report: (cause: unknown) => void
  }
) {
  const { show, error, groups, pools, validateGroups, vectorReason, classifierReason, indexError, indexChecking, report } =
    deps
  const previewText = ref('')
  const previewModel = ref('')
  const previewing = ref(false)
  const decision = ref<IntentDecision>()
  const requestModels = computed(() => [
    ...new Set(pools.value.map(pool => pool.modelMatcher).filter(matcher => matcher && !/[?*[]/.test(matcher)))
  ])
  async function preview() {
    if (
      !draft.value ||
      previewing.value ||
      vectorReason.value ||
      classifierReason.value ||
      indexError.value ||
      indexChecking.value ||
      !validateGroups()
    )
      return
    const snapshot = JSON.stringify(draft.value)
    const text = previewText.value
    const model = previewModel.value
    previewing.value = true
    error.value = ''
    decision.value = undefined
    try {
      const result = await intentApi.preview(protocol(), { ...draft.value, groups: groups.value }, text, model)
      if (
        show.value &&
        snapshot === JSON.stringify(draft.value) &&
        text === previewText.value &&
        model === previewModel.value
      )
        decision.value = result
    } catch (cause) {
      if (snapshot === JSON.stringify(draft.value) && text === previewText.value && model === previewModel.value) {
        decision.value = intentPreviewFailure(cause)
        report(cause)
      }
    } finally {
      previewing.value = false
    }
  }
  return { previewText, previewModel, previewing, decision, requestModels, preview }
}
