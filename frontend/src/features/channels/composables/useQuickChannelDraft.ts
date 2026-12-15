// 快速添加草稿：输入检测与名称生成，独立于详细表单和网络请求。
import { computed, reactive, ref, toRefs } from 'vue'
import { parseQuickInput } from '@/features/channels/utils/quickInputParser'

export function useQuickChannelDraft() {
  // 快速添加模式的数据
  const quickInput = ref('')
  const quickChannelName = ref('')
  const detected = reactive(parseQuickInput(''))
  const { detectedBaseUrl, detectedBaseUrls, detectedApiKeys, detectedChannelName, detectedServiceType } =
    toRefs(detected)

  // 生成随机字符串
  const generateRandomString = (length: number): string => {
    const chars = 'abcdefghijklmnopqrstuvwxyz0123456789'
    let result = ''
    for (let i = 0; i < length; i++) {
      result += chars.charAt(Math.floor(Math.random() * chars.length))
    }
    return result
  }

  // 从 URL 提取二级域名
  const extractDomain = (url: string): string => {
    try {
      const hostname = new URL(url).hostname
      // 移除 www. 前缀
      const cleanHost = hostname.replace(/^www\./, '')
      const parts = cleanHost.split('.')

      return parts.length === 1 ? cleanHost : parts[parts.length - 2]
    } catch {
      return 'channel'
    }
  }

  // 随机后缀和生成的渠道名称
  const randomSuffix = ref(generateRandomString(6))

  const generatedChannelName = computed(() => {
    const name = quickChannelName.value.trim() || detectedChannelName.value
    if (name) return name
    const domain = detectedBaseUrl.value ? extractDomain(detectedBaseUrl.value) : 'channel'
    return `${domain}-${randomSuffix.value}`
  })

  const parse = (useFullUrl: boolean) => {
    Object.assign(detected, parseQuickInput(quickInput.value, { useFullUrl }))
  }

  const reset = () => {
    quickInput.value = ''
    quickChannelName.value = ''
    Object.assign(detected, parseQuickInput(''))
    randomSuffix.value = generateRandomString(6)
  }

  return {
    quickInput,
    quickChannelName,
    detectedBaseUrl,
    detectedBaseUrls,
    detectedApiKeys,
    detectedChannelName,
    detectedServiceType,
    generatedChannelName,
    parse,
    reset
  }
}
