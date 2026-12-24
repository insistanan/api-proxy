// 详细表单的字段校验规则与整体有效性判断；只读草稿与分组状态，不做网络请求。
import { computed, type Ref } from 'vue'
import { validateProxyUrl } from '@/shared/utils/proxyUrl'
import { isPositiveInteger } from '@/features/channels/utils/branchConcurrency'
import { isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'
import { validateEmbeddingsDimensions, type ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import type { ChannelModalProps } from '@/features/channels/composables/channelModalTypes'

interface UseChannelFormValidationDeps {
  props: ChannelModalProps
  form: ChannelFormState
  poolsLoading: Ref<boolean>
  poolLoadError: Ref<string>
}

export function splitChannelBaseUrls(value: string): string[] {
  return value
    .split('\n')
    .map(url => url.trim())
    .filter(Boolean)
}

function parseUrl(value: string): URL | undefined {
  try {
    return new URL(value)
  } catch {
    return undefined
  }
}

export function useChannelFormValidation({ props, form, poolsLoading, poolLoadError }: UseChannelFormValidationDeps) {
  const rules = {
    required: (value: string) => !!value?.trim() || '此字段为必填项',
    urlOptional: (value: string) => !value || !!parseUrl(value) || '请输入有效的URL',
    baseUrls: (value: string) => {
      if (!value) return '此字段为必填项'
      const urls = splitChannelBaseUrls(value)
      if (!urls.length) return '请至少输入一个 URL'
      const invalidUrl = urls.find(url => !parseUrl(url))
      return invalidUrl ? `无效的 URL: ${invalidUrl}` : true
    },
    proxyUrl: (value: string) =>
      form.proxyMode !== 'custom' || validateProxyUrl(value, '使用独立代理时必须填写代理地址'),
    maxConcurrency: (value: unknown) => {
      const limit = Number(value)
      return (Number.isSafeInteger(limit) && limit > 0) || '请输入正整数'
    },
    maxBranchConcurrency: (value: unknown) => isPositiveInteger(value) || '请输入大于零的整数',
    embeddingsDimensions: (value: unknown) => validateEmbeddingsDimensions(value) || true
  }

  const isImagesProtocolValid = computed(
    () =>
      props.channelType !== 'images' ||
      (isImagesServiceType(form.serviceType) && (form.serviceType !== 'responses' || !!form.responsesModel.trim()))
  )

  const isFormValid = computed(
    () =>
      !poolsLoading.value &&
      !poolLoadError.value &&
      rules.maxConcurrency(form.maxConcurrency) === true &&
      rules.maxBranchConcurrency(form.maxBranchConcurrency) === true &&
      rules.required(form.name) === true &&
      !!form.serviceType &&
      !!parseUrl(form.baseUrl) &&
      form.apiKeys.length > 0 &&
      isImagesProtocolValid.value &&
      (!form.visionLayerEnabled || !!form.visionLayerChannelId) &&
      rules.proxyUrl(form.proxyUrl) === true &&
      (props.channelType !== 'embeddings' || rules.embeddingsDimensions(form.embeddingsDimensions) === true)
  )

  return { rules, isFormValid, isImagesProtocolValid }
}
