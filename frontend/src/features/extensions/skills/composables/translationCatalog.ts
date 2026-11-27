// 翻译渠道目录：协议渠道列表、模型可用率统计与渠道模型选项加载。
import { computed, ref } from 'vue'
import {
  channelApiByType,
  fetchUpstreamModels,
  type ApiTab,
  type AvailabilityCounts,
  type Channel,
  type ModelAvailabilityRow,
  type SkillLanguage
} from '@/api'
import { CONVERSATION_PROTOCOLS, getModelAvailability } from '@/features/channels'

export type TranslationApiTab = Extract<ApiTab, 'messages' | 'responses' | 'gemini' | 'chat'>
type TranslationChannel = { protocol: TranslationApiTab; channel: Channel; key: string }
type TranslationAvailability = { protocol: TranslationApiTab; row: ModelAvailabilityRow }

// 单个技能（或批量任务）的翻译编辑状态。
export type TranslationState = {
  original: string
  language: SkillLanguage
  translated: string
  error: string
  translating: boolean
  translationRequestId: number
  saving: boolean
  channel: string | null
  model: string
  modelOptions: Array<{ title: string; value: string }>
  modelsLoading: boolean
  modelsError: string
}

export const TRANSLATION_PROTOCOLS: readonly TranslationApiTab[] = CONVERSATION_PROTOCOLS
export const TRANSLATION_PROTOCOL_LABELS: Record<TranslationApiTab, string> = {
  messages: 'Messages',
  responses: 'Responses',
  gemini: 'Gemini',
  chat: 'Chat'
}

export const createTranslationState = (): TranslationState => ({
  original: '',
  language: 'en',
  translated: '',
  error: '',
  translating: false,
  translationRequestId: 0,
  saving: false,
  channel: null,
  model: '',
  modelOptions: [],
  modelsLoading: false,
  modelsError: ''
})

export const normalizeTranslationModel = (value: unknown): string => {
  if (typeof value === 'string') return value.trim()
  if (!value || typeof value !== 'object') return ''

  const record = value as Record<string, unknown>
  for (const key of ['value', 'id', 'title']) {
    const candidate = record[key]
    if (typeof candidate === 'string' && candidate.trim()) return candidate.trim()
  }
  return ''
}

const availabilitySampleSize = (row: AvailabilityCounts) =>
  row.success + row.failure + row.unsupported + row.credential + row.rateLimited
const availabilitySample = (row: ModelAvailabilityRow) => {
  const recentTotal = availabilitySampleSize(row.recent)
  if (recentTotal > 0) return { counts: row.recent, total: recentTotal, period: 0, label: '近 1 小时' }
  const total = availabilitySampleSize(row)
  return total > 0 ? { counts: row, total, period: 1, label: '24 小时' } : null
}

export function createTranslationCatalog() {
  const translationChannels = ref<TranslationChannel[]>([])
  const modelAvailabilityRows = ref<TranslationAvailability[]>([])
  const modelAvailabilityLoading = ref(false)
  const modelAvailabilityError = ref('')
  const translationChannelError = ref('')
  let modelAvailabilityController: AbortController | null = null
  const translationModelRequestIds = new WeakMap<TranslationState, number>()

  const rankedAvailabilityRows = computed(() =>
    modelAvailabilityRows.value
      .flatMap(({ protocol, row }) => {
        const target = translationChannels.value.find(
          item => item.protocol === protocol && item.channel.id === row.channelId
        )
        const sample = availabilitySample(row)
        return target && sample ? [{ target, row, sample }] : []
      })
      .sort(
        (left, right) =>
          left.sample.period - right.sample.period ||
          right.sample.counts.success / right.sample.total - left.sample.counts.success / left.sample.total ||
          right.sample.total - left.sample.total ||
          right.row.lastSeen - left.row.lastSeen
      )
  )
  const recommendedTranslation = computed(() => rankedAvailabilityRows.value[0] ?? null)
  const translationRecommendation = computed(() => {
    if (modelAvailabilityLoading.value) return '正在读取模型观测数据，并为翻译推荐可用率最高的模型。'
    const best = recommendedTranslation.value
    if (!best) {
      const errors = [translationChannelError.value, modelAvailabilityError.value].filter(Boolean).join('；')
      return errors
        ? `无法读取完整的模型统计：${errors}。将使用渠道默认模型或首个可用模型。`
        : '暂无有效请求样本，将使用渠道默认模型或首个可用模型。'
    }
    const rate = ((100 * best.sample.counts.success) / best.sample.total).toFixed(1)
    const partialError = [translationChannelError.value, modelAvailabilityError.value].filter(Boolean).join('；')
    return `按模型观测推荐：${TRANSLATION_PROTOCOL_LABELS[best.target.protocol]} · ${best.target.channel.name} · ${best.row.model}（${best.sample.label}成功率 ${rate}%，${best.sample.total} 次有效请求）${partialError ? `。部分协议统计不可用：${partialError}` : '。'}`
  })
  const translationChannelOptions = computed(() =>
    translationChannels.value.map(item => ({
      title: `${TRANSLATION_PROTOCOL_LABELS[item.protocol]} · ${item.channel.name}`,
      value: item.key
    }))
  )
  const translationChannelByKey = (key: string) => translationChannels.value.find(item => item.key === key)
  const availabilityModelTitle = (model: string, channelKey: string) => {
    const item = rankedAvailabilityRows.value.find(
      candidate => candidate.target.key === channelKey && candidate.row.model === model
    )
    if (!item) return model
    const rate = ((100 * item.sample.counts.success) / item.sample.total).toFixed(1)
    return `${model} · ${item.sample.label} ${rate}%（${item.sample.total} 次）`
  }

  const loadTranslationChannels = async () => {
    const channelResults = await Promise.allSettled(
      TRANSLATION_PROTOCOLS.map(protocol => channelApiByType(protocol).getChannels())
    )
    translationChannels.value = channelResults.flatMap((result, index) => {
      if (result.status !== 'fulfilled') return []
      const protocol = TRANSLATION_PROTOCOLS[index]
      return result.value.channels
        .filter(
          channel =>
            !channel.excludeFromConversation &&
            channel.status !== 'deleted' &&
            channel.status !== 'disabled' &&
            channel.status !== 'suspended'
        )
        .map(channel => ({ protocol, channel, key: JSON.stringify([protocol, channel.id || channel.index]) }))
    })
    translationChannelError.value = channelResults
      .flatMap((result, index) =>
        result.status === 'rejected'
          ? [
              `${TRANSLATION_PROTOCOL_LABELS[TRANSLATION_PROTOCOLS[index]]} 渠道加载失败：${result.reason instanceof Error ? result.reason.message : String(result.reason)}`
            ]
          : []
      )
      .join('；')
  }

  const loadTranslationAvailability = async () => {
    modelAvailabilityController?.abort()
    const controller = new AbortController()
    modelAvailabilityController = controller
    modelAvailabilityLoading.value = true
    modelAvailabilityError.value = ''
    try {
      const results = await Promise.allSettled(
        TRANSLATION_PROTOCOLS.map(protocol => getModelAvailability(protocol, controller.signal))
      )
      if (modelAvailabilityController !== controller) return
      modelAvailabilityRows.value = results.flatMap((result, index) =>
        result.status === 'fulfilled'
          ? result.value.rows.map(row => ({ protocol: TRANSLATION_PROTOCOLS[index], row }))
          : []
      )
      modelAvailabilityError.value = results
        .flatMap((result, index) =>
          result.status === 'rejected'
            ? [
                `${TRANSLATION_PROTOCOL_LABELS[TRANSLATION_PROTOCOLS[index]]} 统计读取失败：${result.reason instanceof Error ? result.reason.message : String(result.reason)}`
              ]
            : []
        )
        .join('；')
    } catch (availabilityError) {
      if (controller.signal.aborted || modelAvailabilityController !== controller) return
      modelAvailabilityRows.value = []
      modelAvailabilityError.value = availabilityError instanceof Error ? availabilityError.message : '读取模型可用率失败'
    } finally {
      if (modelAvailabilityController === controller) modelAvailabilityLoading.value = false
    }
  }

  const loadTranslationModels = async (channelKey: string | null, state: TranslationState) => {
    const requestId = (translationModelRequestIds.get(state) || 0) + 1
    translationModelRequestIds.set(state, requestId)
    const selectedChannel = channelKey ? translationChannelByKey(channelKey) : undefined
    const channel = selectedChannel?.channel
    state.modelOptions = []
    state.modelsError = ''
    state.modelsLoading = false

    if (!channelKey || !channel || !selectedChannel) {
      state.modelsError = '未找到所选协议渠道'
      return
    }
    const apiKey = channel.apiKeys.find(key => key.trim())
    const observedModels = rankedAvailabilityRows.value
      .filter(item => item.target.key === channelKey)
      .map(item => item.row.model)
    const configuredModel = channel.defaultModel?.trim()
    const knownModels = [...new Set([...observedModels, ...(configuredModel ? [configuredModel] : [])])]
    state.modelOptions = knownModels.map(id => ({ title: availabilityModelTitle(id, channelKey), value: id }))
    state.model ||= knownModels[0] ?? ''
    if (!apiKey) {
      state.modelsError = '所选渠道未配置 API Key'
      return
    }

    state.modelsLoading = true
    try {
      const result = await fetchUpstreamModels(channel.baseUrl, apiKey, channel.serviceType, {
        baseUrls: channel.baseUrls,
        insecureSkipVerify: channel.insecureSkipVerify,
        proxyMode: channel.proxyMode,
        proxyUrl: channel.proxyMode === 'custom' ? channel.proxyUrl?.trim() : ''
      })
      if (translationModelRequestIds.get(state) !== requestId) return

      const models = new Set([...knownModels, ...result.data.map(model => model.id.trim()).filter(Boolean)])
      state.modelOptions = [...models].map(id => ({ title: availabilityModelTitle(id, channelKey), value: id }))
      state.model ||= state.modelOptions[0]?.value ?? ''
      if (!models.size) state.modelsError = '未找到可用模型，可手动输入模型 ID'
    } catch (modelError) {
      if (translationModelRequestIds.get(state) !== requestId) return
      state.modelsError = modelError instanceof Error ? modelError.message : '获取模型列表失败，可手动输入模型 ID'
    } finally {
      if (translationModelRequestIds.get(state) === requestId) state.modelsLoading = false
    }
  }

  const dispose = () => {
    modelAvailabilityController?.abort()
  }

  return {
    translationChannels,
    translationChannelError,
    modelAvailabilityLoading,
    modelAvailabilityError,
    recommendedTranslation,
    translationRecommendation,
    translationChannelOptions,
    translationChannelByKey,
    loadTranslationChannels,
    loadTranslationAvailability,
    loadTranslationModels,
    dispose
  }
}

export type TranslationCatalog = ReturnType<typeof createTranslationCatalog>
