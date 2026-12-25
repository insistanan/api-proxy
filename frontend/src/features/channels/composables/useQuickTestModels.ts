// 快捷测试弹窗的模型候选加载：合并默认模型、映射目标与上游探测结果，只接受最新一次请求。
import { onScopeDispose, ref } from 'vue'
import { channelsApi } from '@/api/channels'
import { errorMessage } from '@/shared/utils/errors'
import type { ApiTab, Channel } from '@/types'

type ModelOption = { title: string; value: string }

function mappedModels(channel: Channel) {
  return Object.entries(channel.modelMapping || {}).flatMap(([source, targets]) =>
    targets.filter(target => !channel.modelMappingChannels?.[source]?.[target])
  )
}

export function configuredQuickTestModels(channel: Channel) {
  return [channel.defaultModel, ...mappedModels(channel)].filter((model): model is string => !!model?.trim())
}

export function useQuickTestModels(channel: () => Channel | null, apiType: () => ApiTab) {
  const modelOptions = ref<ModelOption[]>([])
  const isLoadingModels = ref(false)
  const modelLoadError = ref('')
  let requestId = 0

  const cancel = () => {
    requestId++
    isLoadingModels.value = false
  }

  const loadModels = async (onFirstModel?: (model: string) => void) => {
    const target = channel()
    const current = ++requestId
    if (!target) {
      isLoadingModels.value = false
      return
    }
    const baseUrls = (target.baseUrls?.length ? target.baseUrls : [target.baseUrl]).filter(
      url => url.trim() && !target.disabledBaseUrls?.includes(url)
    )
    const keys = target.apiKeys.filter(key => !target.disabledApiKeys?.includes(key))
    const baseUrl = baseUrls[0] || ''
    if (!keys.length && !target.builtinProvider) {
      isLoadingModels.value = false
      modelLoadError.value = '没有启用的 API 密钥，请先在渠道设置中启用。'
      return
    }
    if (!baseUrl) {
      isLoadingModels.value = false
      modelLoadError.value = '渠道未配置有效的上游地址，无法获取模型列表。'
      return
    }
    isLoadingModels.value = true
    modelLoadError.value = ''
    try {
      const response = await channelsApi.discoverUpstreamModels({
        baseUrl,
        baseUrls,
        apiKey: keys[0] || '',
        serviceType: target.serviceType,
        channelType: apiType(),
        clientIdentityMode: target.clientIdentityMode,
        insecureSkipVerify: target.insecureSkipVerify,
        proxyMode: target.proxyMode,
        proxyUrl: target.proxyUrl
      })
      if (current !== requestId) return
      const defaultModel = target.defaultModel?.trim() || ''
      const discoveredModels = response.data.map(item => item.id?.trim()).filter((model): model is string => !!model)
      const models = Array.from(new Set([defaultModel, ...mappedModels(target), ...discoveredModels].filter(Boolean)))
      modelOptions.value = models.map(model => ({ title: model, value: model }))
      if (models.length > 0) onFirstModel?.(models[0])
      if (discoveredModels.length === 0) {
        modelLoadError.value = '上游未返回可用模型，请直接输入模型名称。'
      }
    } catch (error) {
      if (current !== requestId) return
      modelLoadError.value = `获取模型列表失败：${errorMessage(error, '未知错误')}。仍可直接输入模型名称。`
    } finally {
      if (current === requestId) isLoadingModels.value = false
    }
  }

  onScopeDispose(cancel)
  return { modelOptions, isLoadingModels, modelLoadError, loadModels, cancel }
}
