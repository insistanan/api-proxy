// 渠道编辑器的模型探测与候选缓存；只操作传入的草稿，不提交渠道配置。
import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { channelsApi, channelApiByType } from '@/features/channels/services/channels'
import type { UpstreamModelsRequest } from '@/types'
import { ApiError } from '@/shared/services/http'
import { imagesProtocolLabel } from '@/features/channels/utils/imagesChannelProtocol'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import type { ChannelModalProps } from '@/features/channels/composables/useChannelModal'
import type { useQuickChannelDraft } from '@/features/channels/composables/useQuickChannelDraft'

type ModelOption = { title: string; value: string }

export interface TargetModelCandidates {
  // 只缓存有候选项的结果。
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

const sortedModelOptions = (ids: string[]): ModelOption[] => ids.sort().map(value => ({ title: value, value }))

// 限制多密钥探测并发，避免一次打开下拉就占满浏览器与上游连接；isCurrent 失效后丢弃迟到结果。
async function probeKeyModels(
  keys: string[],
  baseUrl: string,
  serviceType: UpstreamModelsRequest['serviceType'],
  requestOptions: Omit<UpstreamModelsRequest, 'baseUrl' | 'apiKey' | 'serviceType'>,
  statuses: Map<string, KeyModelsStatus>,
  isCurrent: () => boolean
): Promise<Set<string>> {
  const fetchKeyModels = async (apiKey: string) => {
    statuses.set(apiKey, { loading: true, success: false })
    try {
      const response = await channelsApi.discoverUpstreamModels({ baseUrl, apiKey, serviceType, ...requestOptions })
      if (!isCurrent()) return []
      if (!response.data.length) throw new Error('上游返回了空模型目录')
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
  await Promise.all(
    Array.from({ length: workerCount }, async () => {
      while (isCurrent()) {
        const apiKey = keys[nextKey++]
        if (apiKey === undefined) return
        for (const model of await fetchKeyModels(apiKey)) modelIds.add(model.id)
      }
    })
  )
  return modelIds
}

function resolveModelConnection(
  props: ChannelModalProps,
  form: ChannelFormState,
  isQuickMode: boolean,
  quick: Pick<ReturnType<typeof useQuickChannelDraft>, 'detectedBaseUrl' | 'detectedBaseUrls' | 'detectedApiKeys'>
) {
  const useDetected = isQuickMode && props.channelType === 'images'
  const urls = (
    useDetected
      ? quick.detectedBaseUrls.value.length
        ? quick.detectedBaseUrls.value
        : [quick.detectedBaseUrl.value]
      : form.baseUrls.length
        ? form.baseUrls
        : [form.baseUrl]
  )
    .map(url => url.trim())
    .filter(url => url && !form.disabledBaseUrls.includes(url))
  return {
    baseUrl: urls[0] || '',
    baseUrls: urls,
    apiKeys: (useDetected ? quick.detectedApiKeys.value : form.apiKeys).filter(
      key => !form.disabledApiKeys.includes(key)
    ),
    serviceType: form.serviceType,
    channelType: props.channelType,
    clientIdentityMode: form.clientIdentityMode,
    insecureSkipVerify: form.insecureSkipVerify,
    proxyMode: form.proxyMode,
    proxyUrl: form.proxyMode === 'custom' ? form.proxyUrl.trim() : ''
  }
}

function formatMappingTargetOptions(
  channels: Array<{ name: string; serviceType: string; id: string }>,
  kind: ChannelModalProps['channelType']
) {
  return channels.map(channel => ({
    title: `${channel.name}（${kind === 'images' ? imagesProtocolLabel(channel.serviceType) : channel.serviceType}）`,
    value: channel.id
  }))
}

function summarizeModelProbe(
  modelCount: number,
  statuses: Array<KeyModelsStatus | undefined>,
  manual: boolean
): { result: string; error: string } {
  const result =
    manual && modelCount
      ? `获取到 ${modelCount} 个模型` +
        (statuses.filter(status => !status?.success).length
          ? `，${statuses.filter(status => !status?.success).length} 个密钥探测失败`
          : '')
      : ''
  if (!statuses.every(status => status && !status.success)) return { result, error: '' }
  const firstError = statuses.find(status => status?.error)?.error
  return {
    result,
    error: firstError
      ? `无法获取模型列表: ${firstError}`
      : '所有 API Key 都无法获取模型列表,请检查 API 密钥列表中的错误信息'
  }
}

async function loadChannelTargetModels(
  channelType: ChannelModalProps['channelType'],
  channelId: string,
  targetChannelModels: Ref<Partial<Record<string, TargetModelCandidates>>>,
  getRevision: () => number
) {
  const cached = targetChannelModels.value[channelId]
  if (cached?.options || cached?.loading) return
  const revision = getRevision()
  const setCandidates = (candidates: TargetModelCandidates) => {
    targetChannelModels.value = { ...targetChannelModels.value, [channelId]: candidates }
  }
  setCandidates({ loading: true, error: '' })
  try {
    const response = await channelApiByType(channelType).listMappingTargetModels(channelId)
    if (revision !== getRevision()) return
    const options = sortedModelOptions(response.data.map(model => model.id))
    if (!options.length) throw new Error('上游返回了空模型目录')
    setCandidates({ options, loading: false, error: '' })
  } catch (error) {
    if (revision !== getRevision()) return
    const message = error instanceof Error ? error.message : '未知错误'
    setCandidates({ loading: false, error: `无法获取目标渠道的模型列表: ${message}` })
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
  const probeResult = ref('')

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
  const mappingReads = useLatestLoad()
  const modelReads = useLatestLoad(fetchingModels)
  onScopeDispose(() => {
    requestRevision++
  })
  const modelConnection = computed(() => resolveModelConnection(props, form, isQuickMode.value, quick))
  const clearLocalModels = () => {
    probeResult.value = ''
    targetModelOptions.value = []
    modelReads.invalidate()
    fetchModelsError.value = ''
    keyModelsStatus.value.clear()
  }
  const clearModelCandidates = () => {
    clearLocalModels()
    targetChannelModels.value = {}
  }

  // 连接信息变更后不能复用旧上游的候选，也不能让迟到响应写回新草稿。
  watch(modelConnection, clearLocalModels, { flush: 'sync' })
  watch(
    [() => props.show, () => props.channelType],
    () => {
      requestRevision++
      targetChannelOptions.value = []
      mappingTargetChannelsError.value = ''
      mappingReads.invalidate()
      clearModelCandidates()
    },
    { flush: 'sync' }
  )

  // 加载模型映射的目标渠道候选（同协议、可用，排除本渠道）
  const loadMappingTargetChannels = () => {
    const kind = props.channelType
    mappingTargetChannelsError.value = ''
    return mappingReads.run(
      () => channelApiByType(kind).listMappingTargets(props.channel?.id),
      ({ channels }) => {
        if (!Array.isArray(channels)) throw new Error('模型映射目标渠道响应格式无效')
        targetChannelOptions.value = formatMappingTargetOptions(channels, kind)
      },
      error => {
        targetChannelOptions.value = []
        mappingTargetChannelsError.value = `加载模型映射目标渠道失败：${error instanceof Error ? error.message : String(error)}`
      }
    )
  }

  // 获取指定目标渠道的模型列表（使用目标渠道自身的密钥，服务端完成探测）。成功后按渠道缓存，失败不缓存以便重试。
  const fetchChannelTargetModels = (channelId: string) =>
    loadChannelTargetModels(props.channelType, channelId, targetChannelModels, () => requestRevision)

  const fetchTargetModels = (manual = false) => {
    if (fetchingModels.value) return
    if (manual) clearLocalModels()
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

    fetchModelsError.value = ''
    probeResult.value = ''
    return modelReads.run(
      signal =>
        probeKeyModels(
          uncheckedKeys,
          baseUrl,
          serviceType,
          requestOptions,
          keyModelsStatus.value,
          () => !signal.aborted
        ),
      modelIds => {
        for (const option of targetModelOptions.value) modelIds.add(option.value)
        targetModelOptions.value = sortedModelOptions([...modelIds])
        const summary = summarizeModelProbe(
          modelIds.size,
          keysToCheck.map(key => keyModelsStatus.value.get(key)),
          manual
        )
        if (summary.result) probeResult.value = summary.result
        if (summary.error) fetchModelsError.value = summary.error
      },
      error => {
        fetchModelsError.value = error instanceof Error ? error.message : String(error)
      }
    )
  }

  const handleFetchModels = (channelId: string) => {
    return channelId ? fetchChannelTargetModels(channelId) : fetchTargetModels()
  }

  return {
    probeResult,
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
