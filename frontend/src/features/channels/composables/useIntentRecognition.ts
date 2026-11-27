// 意图匹配的识别方式：内置规则 / 向量匹配 / 辅助模型 / 混合模式的切换与启用前校验。
import { computed, type Ref } from 'vue'
import type { IntentConfig, IntentOptions } from '@/features/channels/services/intent'
import type { useIntentEmbedding } from './useIntentEmbedding'
import type { IntentClassifier } from './useIntentClassifier'

export type IntentSimpleMode = NonNullable<IntentConfig['recognitionMode']> | 'custom'

export const simpleModes = [
  { title: '内置规则', value: 'builtin', description: '默认方式：使用内置任务规则，不调用模型。' },
  { title: '向量匹配', value: 'semantic', description: '用同一向量模型比较请求与数据集样本。' },
  { title: '辅助模型', value: 'assistant', description: '使用已配置的 LLM 或 Decisions 渠道判断任务。' },
  { title: '混合模式', value: 'hybrid', description: '按固定顺序尝试选定方式，可靠识别后停止。' }
] satisfies { title: string; value: NonNullable<IntentConfig['recognitionMode']>; description: string }[]
export const stageTitles: Record<string, string> = { builtin: '内置规则', semantic: '向量匹配', assistant: '辅助模型' }
export const hybridCombinations = [
  { title: '内置规则 + 向量匹配', value: 'builtin,semantic' },
  { title: '内置规则 + 辅助模型', value: 'builtin,assistant' },
  { title: '内置规则 + 向量匹配 + 辅助模型', value: 'builtin,semantic,assistant' },
  { title: '向量匹配 + 辅助模型', value: 'semantic,assistant' }
]
export const strategies = [
  { title: '自动综合匹配（推荐）', value: 'auto' },
  { title: '语义相似度', value: 'semantic' },
  { title: '仅按难度分级', value: 'complexity' },
  { title: '按难度与反馈自适应选择', value: 'adaptive' },
  { title: '手动正则匹配', value: 'regex' }
]
export const assistantClassifiers = [
  { title: 'LLM 大模型', value: 'llm' },
  { title: 'Decisions 决策模型', value: 'decisions' }
]
export const classifiers = [
  { title: '内置规则 · 不调用额外模型', value: 'heuristic' },
  ...assistantClassifiers,
  { title: '旧版规则 + LLM', value: 'hybrid' }
]
export const strategyTitle = (strategy: IntentConfig['strategy']) =>
  strategies.find(item => item.value === strategy)?.title ?? strategy

export function useIntentRecognition(
  draft: Ref<IntentConfig | undefined>,
  options: Ref<IntentOptions>,
  embedding: ReturnType<typeof useIntentEmbedding>,
  classifier: Pick<IntentClassifier, 'classifierOptions' | 'usesDecisions' | 'selectClassifier'>
) {
  const recognitionStages = computed(() =>
    draft.value?.recognitionMode === 'hybrid'
      ? (draft.value.hybridMatchers ?? [])
      : draft.value?.recognitionMode
        ? [draft.value.recognitionMode]
        : []
  )
  const usesEmbedding = computed(() =>
    draft.value?.recognitionMode
      ? recognitionStages.value.includes('semantic')
      : draft.value?.strategy === 'semantic' ||
        (draft.value?.strategy === 'auto' && draft.value.taskMatcher === 'semantic')
  )
  const usesAssistant = computed(() => recognitionStages.value.includes('assistant'))
  const needsClassifier = computed(() => ['auto', 'complexity', 'adaptive'].includes(draft.value?.strategy ?? ''))
  const simpleMode = computed<IntentSimpleMode>({
    get() {
      if (!draft.value || draft.value.strategy !== 'auto') return 'custom'
      if (draft.value.recognitionMode) return draft.value.recognitionMode
      return 'custom'
    },
    set(mode) {
      if (!draft.value || mode === 'custom') return
      draft.value.strategy = 'auto'
      draft.value.recognitionMode = mode
      draft.value.hybridMatchers = mode === 'hybrid' ? ['builtin', 'semantic'] : []
      syncRecognition()
    }
  })
  const hybridCombination = computed(() => draft.value?.hybridMatchers?.join(',') ?? '')
  const vectorReason = computed(() => {
    if (!usesEmbedding.value || !draft.value) return ''
    if (embedding.vectorChecking.value && !embedding.localStatus.value) return '正在检查向量模型状态'
    if (draft.value.embeddingSource === 'local') {
      if (embedding.vectorLoadError.value) return embedding.vectorLoadError.value
      if (!embedding.localStatus.value?.ready) return '本地向量模型尚未就绪，请安装、启动并预热'
      if (draft.value.embeddingModel !== embedding.localStatus.value.manifest.modelName)
        return '请选择已安装的本地向量模型'
    } else {
      if (embedding.embeddingOptionsError.value) return embedding.embeddingOptionsError.value
      if (
        !options.value.embeddings.some(channel => channel.id === draft.value?.embeddingChannel) ||
        !draft.value.embeddingModel.trim()
      )
        return '请选择可用的 Embeddings 渠道和向量模型'
    }
    return ''
  })
  const classifierReason = computed(() => {
    if (!draft.value) return ''
    if (
      draft.value.recognitionMode
        ? !usesAssistant.value
        : !needsClassifier.value || draft.value.classifier === 'heuristic'
    )
      return ''
    if (!classifier.classifierOptions.value.length)
      return classifier.usesDecisions.value ? '没有可用的 Decisions 渠道' : '没有可用的辅助判断渠道'
    if (!classifier.classifierOptions.value.some(option => option.id === draft.value?.classifierChannel))
      return '请选择辅助判断渠道'
    return draft.value.classifierModel.trim() ? '' : '请选择辅助判断模型'
  })
  function syncRecognition() {
    if (!draft.value) return
    draft.value.taskMatcher = recognitionStages.value.includes('semantic') ? 'semantic' : 'builtin'
    if (usesAssistant.value) {
      if (!['llm', 'decisions'].includes(draft.value.classifier)) classifier.selectClassifier('llm')
    } else draft.value.classifier = 'heuristic'
  }
  function selectHybridCombination(value: string) {
    if (!draft.value || !hybridCombinations.some(item => item.value === value)) return
    draft.value.hybridMatchers = value.split(',') as NonNullable<IntentConfig['hybridMatchers']>
    syncRecognition()
  }
  return {
    simpleMode,
    usesEmbedding,
    usesAssistant,
    needsClassifier,
    hybridCombination,
    selectHybridCombination,
    vectorReason,
    classifierReason
  }
}
