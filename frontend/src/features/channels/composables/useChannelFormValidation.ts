// 详细表单的字段校验规则与整体有效性判断；只读草稿与分组状态，不做网络请求。
import { computed, reactive, type Ref } from 'vue'
import { isPositiveInteger } from '@/features/channels/utils/branchConcurrency'
import { isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'
import { validateEmbeddingsDimensions, type ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import type { ChannelModalProps } from '@/features/channels/composables/useChannelModal'

interface UseChannelFormValidationDeps {
  props: ChannelModalProps
  form: ChannelFormState
  poolsLoading: Ref<boolean>
  poolLoadError: Ref<string>
}

export function useChannelFormValidation({ props, form, poolsLoading, poolLoadError }: UseChannelFormValidationDeps) {
  // 工具函数
  const isValidUrl = (url: string): boolean => {
    try {
      new URL(url)
      return true
    } catch {
      return false
    }
  }

  // 表单验证错误
  const errors = reactive({
    name: '',
    serviceType: '',
    baseUrl: '',
    website: ''
  })

  // 验证规则
  const rules = {
    required: (value: string) => !!value?.trim() || '此字段为必填项',
    url: (value: string) => {
      try {
        new URL(value)
        return true
      } catch {
        return '请输入有效的URL'
      }
    },
    urlOptional: (value: string) => {
      if (!value) return true
      try {
        new URL(value)
        return true
      } catch {
        return '请输入有效的URL'
      }
    },
    baseUrls: (value: string) => {
      if (!value) return '此字段为必填项'
      const urls = value
        .split('\n')
        .map(s => s.trim())
        .filter(Boolean)
      if (urls.length === 0) return '请至少输入一个 URL'
      for (const url of urls) {
        try {
          new URL(url)
        } catch {
          return `无效的 URL: ${url}`
        }
      }
      return true
    },
    proxyUrl: (value: string) => {
      if (form.proxyMode !== 'custom') return true
      const raw = value?.trim()
      if (!raw) return '使用独立代理时必须填写代理地址'
      try {
        const parsed = new URL(raw)
        if (!['http:', 'https:', 'socks5:', 'socks5h:'].includes(parsed.protocol)) {
          return '仅支持 http、https、socks5 和 socks5h 协议'
        }
        if (!parsed.hostname) return '代理地址必须包含主机'
        if ((parsed.pathname && parsed.pathname !== '/') || parsed.search || parsed.hash) {
          return '代理地址不能包含路径、查询参数或片段'
        }
        return true
      } catch {
        return '请输入有效的代理地址'
      }
    }
  }

  const isFormValid = computed(() => {
    return (
      !poolsLoading.value && !poolLoadError.value &&
      Number.isSafeInteger(Number(form.maxConcurrency)) && Number(form.maxConcurrency) > 0 &&
      isPositiveInteger(form.maxBranchConcurrency) &&
      form.name.trim() && form.serviceType && form.baseUrl.trim() && isValidUrl(form.baseUrl) && form.apiKeys.length > 0 && isImagesProtocolValid.value &&
      (!form.visionLayerEnabled || form.visionLayerChannelId) &&
      (form.proxyMode !== 'custom' || rules.proxyUrl(form.proxyUrl) === true) &&
      (props.channelType !== 'embeddings' || !validateEmbeddingsDimensions(form.embeddingsDimensions))
    )
  })

  const isImagesProtocolValid = computed(() => props.channelType !== 'images' || (
    isImagesServiceType(form.serviceType) && (form.serviceType !== 'responses' || !!form.responsesModel.trim())
  ))

  return { errors, rules, isFormValid, isImagesProtocolValid }
}
