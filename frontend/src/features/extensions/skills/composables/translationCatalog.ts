// 翻译渠道目录：协议渠道列表、模型可用率统计与渠道模型选项加载。
import { computed, ref } from 'vue'
import { channelApiByType, fetchUpstreamModels } from '@/features/channels'
import type { ApiTab, AvailabilityCounts, Channel, ModelAvailabilityRow, SkillLanguage } from '@/types'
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

const channelKeyFor = (protocol: TranslationApiTab, id: string | number | undefined) => JSON.stringify([protocol, id])

function protocolErrors(results: PromiseSettledResult<unknown>[], action: string) {
  return results.flatMap((result, index) => {
    if (result.status === 'fulfilled') return []
    const reason = result.reason instanceof Error ? result.reason.message : String(result.reason)
    return [`${TRANSLATION_PROTOCOL_LABELS[TRANSLATION_PROTOCOLS[index]]} ${action}：${reason}`]
  }).join('；')
}

// 按样本时段、成功率、样本量、最近出现时间排序；只保留能对应到当前渠道且有有效样本的行。
function rankAvailabilityRows(channels: TranslationChannel[], rows: TranslationAvailability[]) {
  const channelsById = new Map<string, TranslationChannel>()
  for (const item of channels) {
    const key = channelKeyFor(item.protocol, item.channel.id)
    if (!channelsById.has(key)) channelsById.set(key, item)
  }
  return rows
    .flatMap(({ protocol, row }) => {
      const target = channelsById.get(channelKeyFor(protocol, row.channelId))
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
}

// 每个渠道内同名模型只取排名最高的一行生成标题。
function buildModelTitles(ranked: ReturnType<typeof rankAvailabilityRows>) {
  const byChannel = new Map<string, Map<string, string>>()
  for (const { target, row, sample } of ranked) {
    let titles = byChannel.get(target.key)
    if (!titles) {
      titles = new Map()
      byChannel.set(target.key, titles)
    }
    if (titles.has(row.model)) continue
    const rate = ((100 * sample.counts.success) / sample.total).toFixed(1)
    titles.set(row.model, `${row.model} · ${sample.label} ${rate}%（${sample.total} 次）`)
  }
  return byChannel
}

export function createTranslationCatalog() {
  const translationChannels = ref<TranslationChannel[]>([])
  const modelAvailabilityRows = ref<TranslationAvailability[]>([])
  const modelAvailabilityLoading = ref(false)
  const modelAvailabilityError = ref('')
  const translationChannelError = ref('')
  let modelAvailabilityController: AbortController | null = null
  const translationModelRequestIds = new WeakMap<TranslationState, number>()

  const rankedAvailabilityRows = computed(() => rankAvailabilityRows(translationChannels.value, modelAvailabilityRows.value))
  const recommendedTranslation = computed(() => rankedAvailabilityRows.value[0] ?? null)
  const defaultChannelKey = computed(() =>
    recommendedTranslation.value?.target.key ??
    translationChannels.value.find(item => item.channel.defaultModel?.trim())?.key ??
    translationChannels.value[0]?.key ?? null
  )
  const translationRecommendation = computed(() => {
    if (modelAvailabilityLoading.value) return '正在读取模型观测数据，并为翻译推荐可用率最高的模型。'
    const best = recommendedTranslation.value
    const errors = [translationChannelError.value, modelAvailabilityError.value].filter(Boolean).join('；')
    if (!best) {
      return errors
        ? `无法读取完整的模型统计：${errors}。将使用渠道默认模型或首个可用模型。`
        : '暂无有效请求样本，将使用渠道默认模型或首个可用模型。'
    }
    const rate = ((100 * best.sample.counts.success) / best.sample.total).toFixed(1)
    return `按模型观测推荐：${TRANSLATION_PROTOCOL_LABELS[best.target.protocol]} · ${best.target.channel.name} · ${best.row.model}（${best.sample.label}成功率 ${rate}%，${best.sample.total} 次有效请求）${errors ? `。部分协议统计不可用：${errors}` : '。'}`
  })
  const translationChannelOptions = computed(() =>
    translationChannels.value.map(item => ({
      title: `${TRANSLATION_PROTOCOL_LABELS[item.protocol]} · ${item.channel.name}`,
      value: item.key
    }))
  )
  const translationChannelByKey = (key: string) => translationChannels.value.find(item => item.key === key)
  const modelTitlesByChannel = computed(() => buildModelTitles(rankedAvailabilityRows.value))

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
        .map(channel => ({ protocol, channel, key: channelKeyFor(protocol, channel.id || channel.index) }))
    })
    translationChannelError.value = protocolErrors(channelResults, '渠道加载失败')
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
      modelAvailabilityError.value = protocolErrors(results, '统计读取失败')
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
    const entry = channelKey ? translationChannelByKey(channelKey) : undefined
    const channel = entry?.channel
    state.modelOptions = []
    state.modelsError = ''
    state.modelsLoading = false

    if (!channelKey || !channel) {
      state.modelsError = '未找到所选协议渠道'
      return
    }
    const apiKey = channel.apiKeys.find(key => key.trim() && !channel.disabledApiKeys?.includes(key))
    const baseUrls = (channel.baseUrls?.length ? channel.baseUrls : [channel.baseUrl])
      .filter(url => url.trim() && !channel.disabledBaseUrls?.includes(url))
    const models = new Set(modelTitlesByChannel.value.get(channelKey)?.keys())
    const configuredModel = channel.defaultModel?.trim()
    if (configuredModel) models.add(configuredModel)
    const applyModelOptions = () => {
      const titles = modelTitlesByChannel.value.get(channelKey)
      state.modelOptions = Array.from(models, value => ({ title: titles?.get(value) ?? value, value }))
      state.model ||= state.modelOptions[0]?.value ?? ''
    }
    applyModelOptions()
    if (!apiKey || !baseUrls.length) {
      state.modelsError = !apiKey ? '所选渠道没有启用的 API Key' : '所选渠道没有启用的上游地址'
      return
    }

    state.modelsLoading = true
    try {
      const result = await fetchUpstreamModels(baseUrls[0], apiKey, channel.serviceType, {
        baseUrls,
        channelType: entry.protocol,
        clientIdentityMode: channel.clientIdentityMode,
        insecureSkipVerify: channel.insecureSkipVerify,
        httpVersion: channel.httpVersion,
        proxyMode: channel.proxyMode,
        proxyUrl: channel.proxyMode === 'custom' ? channel.proxyUrl?.trim() : ''
      })
      if (translationModelRequestIds.get(state) !== requestId) return

      for (const model of result.data) {
        const id = model.id.trim()
        if (id) models.add(id)
      }
      applyModelOptions()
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
    defaultChannelKey,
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
