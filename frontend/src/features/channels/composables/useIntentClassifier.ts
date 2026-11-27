// 意图匹配的辅助判断渠道：Kilo 共享入口身份保留、渠道与默认模型选择。
import { computed, type Ref } from 'vue'
import type { ClassifierOption, IntentConfig, IntentOptions } from '@/features/channels/services/intent'

export function useIntentClassifier(draft: Ref<IntentConfig | undefined>, options: Ref<IntentOptions>) {
  const usesDecisions = computed(() => draft.value?.classifier === 'decisions' || draft.value?.classifier === 'systemone')
  const classifierOptions = computed<ClassifierOption[]>(() =>
    options.value.classifiers
      .filter(option => (usesDecisions.value ? option.kind === 'decisions' : option.kind !== 'decisions'))
      .map(option => {
        // 旧配置保留四入口中的任一稳定 ID；页面仍只显示一个共享选项。
        const savedId = draft.value?.classifierChannel ?? ''
        const id =
          option.builtin && option.sharedKey === 'kilo' && /^builtin-kilo-(messages|responses|chat|gemini)$/.test(savedId)
            ? savedId
            : option.id
        const kind = id.startsWith('builtin-kilo-') ? id.slice('builtin-kilo-'.length) : option.kind
        return {
          ...option,
          id,
          kind,
          name: option.builtin && option.sharedKey === 'kilo' ? 'Kilo 免费池（四个入口共享）' : option.name
        }
      })
  )
  function selectClassifierChannel(id: string | null) {
    if (!draft.value) return
    draft.value.classifierChannel = id ?? ''
    const option = classifierOptions.value.find(channel => channel.id === id)
    if (option) draft.value.classifierModel = option.defaultModel
  }
  function selectClassifier(classifier: IntentConfig['classifier']) {
    if (!draft.value || draft.value.classifier === classifier) return
    const previousUsesDecisions = usesDecisions.value
    draft.value.classifier = classifier
    if (previousUsesDecisions !== usesDecisions.value) {
      draft.value.classifierChannel = ''
      draft.value.classifierModel = ''
    }
    const [onlyChannel] = classifierOptions.value
    if (
      classifier !== 'heuristic' &&
      !draft.value.classifierChannel &&
      !draft.value.classifierModel &&
      classifierOptions.value.length === 1 &&
      onlyChannel
    ) {
      selectClassifierChannel(onlyChannel.id)
    }
  }
  return { usesDecisions, classifierOptions, selectClassifier, selectClassifierChannel }
}

export type IntentClassifier = ReturnType<typeof useIntentClassifier>
