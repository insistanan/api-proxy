// 渠道编辑器的模型探测与候选缓存；只操作传入的草稿，不提交渠道配置。
import { computed, ref, watch, type Ref } from 'vue'
import { fetchUpstreamModels, channelApiByType } from '@/features/channels/services/channels'
import { ApiError } from '@/shared/services/http'
import { imagesProtocolLabel } from '@/features/channels/utils/imagesChannelProtocol'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import type { ChannelModalProps } from '@/features/channels/composables/useChannelModal'
import type { useQuickChannelDraft } from '@/features/channels/composables/useQuickChannelDraft'

type ModelOption = { title: string; value: string }

export interface TargetModelCandidates {
  // 没有结果时允许重试；成功返回空列表也要缓存。
  options?: ModelOption[]
  loading: boolean
  error: string
}

interface KeyModelsStatus {
  loading: boolean
  success: boolean
  statusCode?: number
  error?: string
  modelCount?: number
}

const MODEL_PROBE_CONCURRENCY = 4

const sortedModelOptions = (ids: string[]): ModelOption[] =>
  ids.sort().map(value => ({ title: value, value }))

// 限制多密钥探测并发，避免一次打开下拉就占满浏览器与上游连接；isCurrent 失效后丢弃迟到结果。
async function probeKeyModels(
  keys: string[],
  baseUrl: string,
  serviceType: Parameters<typeof fetchUpstreamModels>[2],
  requestOptions: Parameters<typeof fetchUpstreamModels>[3],
  statuses: Map<string, KeyModelsStatus>,
  isCurrent: () => boolean
): Promise<Set<string>> {
  const fetchKeyModels = async (apiKey: string) => {
    statuses.set(apiKey, { loading: true, success: false })
    try {
      const response = await fetchUpstreamModels(baseUrl, apiKey, serviceType, requestOptions)
      if (!isCurrent()) return []
      statuses.set(apiKey, { loading: false, success: true, statusCode: 200, modelCount: response.data.length })
      return response.data
    } catch (error) {
      if (!isCurrent()) return []
      statuses.set(apiKey, {
        loading: false,
        success: false,
        statusCode: error instanceof ApiError ? error.status : 0,
        error: error instanceof Error ? error.message : '未知错误'
      })
      return []
    }
  }

  const modelIds = new Set<string>()
  let nextKey = 0
  const workerCount = Math.min(MODEL_PROBE_CONCURRENCY, keys.length)
  await Promise.all(Array.from({ length: workerCount }, async () => {
    while (isCurrent()) {
      const apiKey = keys[nextKey++]
      if (apiKey === undefined) return
      for (const model of await fetchKeyModels(apiKey)) modelIds.add(model.id)
    }
  }))
  return modelIds
}

function resolveModelConnection(
  props: ChannelModalProps,
  form: ChannelFormState,
  isQuickMode: boolean,
  quick: Pick<ReturnType<typeof useQuickChannelDraft>, 'detectedBaseUrl' | 'detectedBaseUrls' | 'detectedApiKeys'>
) {
  const useDetected = isQuickMode && props.channelType === 'images'
  const urls = (useDetected ? quick.detectedBaseUrls.value.length ? quick.detectedBaseUrls.value : [quick.detectedBaseUrl.value] : form.baseUrls.length ? form.baseUrls : [form.baseUrl])
    .filter(url => url.trim() && !form.disabledBaseUrls.includes(url))
  return {
    baseUrl: urls[0] || '',
    baseUrls: urls,
    apiKeys: (useDetected ? quick.detectedApiKeys.value : form.apiKeys).filter(key => !form.disabledApiKeys.includes(key)),
    serviceType: form.serviceType,
    insecureSkipVerify: form.insecureSkipVerify,
    proxyMode: form.proxyMode,
    proxyUrl: form.proxyMode === 'custom' ? form.proxyUrl.trim() : ''
  }
}

export function useChannelModels(
  props: ChannelModalProps,
  form: ChannelFormState,
  isQuickMode: Ref<boolean>,
  quick: Pick<ReturnType<typeof useQuickChannelDraft>, 'detectedBaseUrl' | 'detectedBaseUrls' | 'detectedApiKeys'>
) {
  // 目标模型列表（从上游获取）
  const targetModelOptions = ref<ModelOption[]>([])
  const fetchingModels = ref(false)
  const fetchModelsError = ref('')

  // 空键代表本渠道；其他键使用经过目标渠道验证的稳定 ID。
  const targetChannelOptions = ref<ModelOption[]>([])
  const mappingTargetChannelsError = ref('')
  const targetChannelModels = ref<Partial<Record<string, TargetModelCandidates>>>({})
  const targetModelsByChannel = computed(() => ({
    '': { options: targetModelOptions.value, loading: fetchingModels.value, error: fetchModelsError.value },
    ...targetChannelModels.value
  }))

  const keyModelsStatus = ref<Map<string, KeyModelsStatus>>(new Map())
  let requestRevision = 0
  let modelRequestRevision = 0
  const modelConnection = computed(() => resolveModelConnection(props, form, isQuickMode.value, quick))
  const clearLocalModels = () => {
    targetModelOptions.value = []
    fetchingModels.value = false
    fetchModelsError.value = ''
    keyModelsStatus.value.clear()
  }
  const clearModelCandidates = () => {
    clearLocalModels()
    targetChannelModels.value = {}
  }

  // 连接信息变更后不能复用旧上游的候选，也不能让迟到响应写回新草稿。
  watch(modelConnection, () => {
    modelRequestRevision++
    clearLocalModels()
  }, { flush: 'sync' })
  watch([() => props.show, () => props.channelType], () => {
    requestRevision++
    targetChannelOptions.value = []
    mappingTargetChannelsError.value = ''
    modelRequestRevision++
    clearModelCandidates()
  }, { flush: 'sync' })

  // 加载模型映射的目标渠道候选（同协议、可用，排除本渠道）
  const loadMappingTargetChannels = async () => {
    const revision = requestRevision
    const kind = props.channelType
    mappingTargetChannelsError.value = ''
    try {
      const response = await channelApiByType(kind).listMappingTargets(props.channel?.id)
      if (revision !== requestRevision) return
      if (!Array.isArray(response.channels)) throw new Error('模型映射目标渠道响应格式无效')
      targetChannelOptions.value = response.channels.map(channel => ({
        title: `${channel.name}（${kind === 'images' ? imagesProtocolLabel(channel.serviceType) : channel.serviceType}）`,
        value: channel.id
      }))
    } catch (error) {
      if (revision !== requestRevision) return
      mappingTargetChannelsError.value = `加载模型映射目标渠道失败：${error instanceof Error ? error.message : String(error)}`
      targetChannelOptions.value = []
    }
  }

  // 获取指定目标渠道的模型列表（使用目标渠道自身的密钥，服务端完成探测）。成功后按渠道缓存，失败不缓存以便重试。
  const fetchChannelTargetModels = async (channelId: string) => {
    const cached = targetChannelModels.value[channelId]
    if (cached?.options || cached?.loading) return

    const revision = requestRevision
    const setCandidates = (candidates: TargetModelCandidates) => {
      targetChannelModels.value = { ...targetChannelModels.value, [channelId]: candidates }
    }
    setCandidates({ loading: true, error: '' })
    try {
      const response = await channelApiByType(props.channelType).listMappingTargetModels(channelId)
      if (revision !== requestRevision) return
      const options = sortedModelOptions(response.data.map(model => model.id))
      setCandidates({ options, loading: false, error: '' })
    } catch (error) {
      if (revision !== requestRevision) return
      const message = error instanceof Error ? error.message : '未知错误'
      setCandidates({ loading: false, error: `无法获取目标渠道的模型列表: ${message}` })
    }
  }

  const fetchTargetModels = async () => {
    if (fetchingModels.value) return
    const revision = modelRequestRevision
    const { baseUrl, apiKeys, serviceType, ...requestOptions } = modelConnection.value
    if (!baseUrl) {
      fetchModelsError.value = '请先填写 Base URL'
      return
    }

    if (form.apiKeys.length > 0 && apiKeys.length === 0) {
      fetchModelsError.value = '所有 API 密钥均已禁用，请先启用一个密钥'
      return
    }
    // 无 API Key 时仍尝试一次空密钥探测（Ollama 等本地上游）
    const keysToCheck = apiKeys.length > 0 ? [...new Set(apiKeys)] : ['']
    // 只缓存成功结果，重新打开下拉时允许失败的密钥重试。
    const uncheckedKeys = keysToCheck.filter(key => !keyModelsStatus.value.get(key)?.success)
    if (uncheckedKeys.length === 0) return

    fetchingModels.value = true
    fetchModelsError.value = ''

    try {
      const isCurrent = () => revision === modelRequestRevision
      const modelIds = await probeKeyModels(uncheckedKeys, baseUrl, serviceType, requestOptions, keyModelsStatus.value, isCurrent)
      if (revision !== modelRequestRevision) return
      for (const option of targetModelOptions.value) modelIds.add(option.value)
      targetModelOptions.value = sortedModelOptions([...modelIds])

      const statuses = keysToCheck.map(key => keyModelsStatus.value.get(key))
      if (statuses.every(status => status && !status.success)) {
        const firstError = statuses.find(status => status?.error)?.error
        fetchModelsError.value = firstError
          ? `无法获取模型列表: ${firstError}`
          : '所有 API Key 都无法获取模型列表,请检查 API 密钥列表中的错误信息'
      }
    } finally {
      if (revision === modelRequestRevision) fetchingModels.value = false
    }
  }

  const handleFetchModels = (channelId: string) => {
    void (channelId ? fetchChannelTargetModels(channelId) : fetchTargetModels())
  }

  return {
    targetModelOptions,
    fetchingModels,
    fetchModelsError,
    targetChannelOptions,
    mappingTargetChannelsError,
    targetModelsByChannel,
    keyModelsStatus,
    handleFetchModels,
    clearModelCandidates,
    loadMappingTargetChannels,
    fetchTargetModels
  }
}
