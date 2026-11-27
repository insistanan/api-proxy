// 快速输入模式编排：粘贴草稿解析、快速/详细模式往返、渠道商预设与快速提交。
import { computed, ref, watch, type ComputedRef, type Ref } from 'vue'
import type { Channel } from '@/api'
import { DEFAULT_BRANCH_CONCURRENCY } from '@/features/channels/utils/branchConcurrency'
import { isImagesServiceType, validateImagesOutputSettings } from '@/features/channels/utils/imagesChannelProtocol'
import { EMBEDDINGS_DIMENSIONS_DEFAULT, supportsChannelClientIdentity, buildImagesOutputSettings, type ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { useQuickChannelDraft } from '@/features/channels/composables/useQuickChannelDraft'
import { resolveChannelPreset, type ChannelPreset, type ChannelPresetEndpoint } from '@/features/channels/utils/channelPresets'
import type { ChannelModalProps, ChannelModalEmit } from '@/features/channels/composables/useChannelModal'

/** 快速输入与详细表单之间往返同步的字段集合。 */
export interface QuickTransferValues {
  urls: string
  keys: string
  name: string
  serviceType: 'openai' | 'gemini' | 'claude' | 'responses' | 'chat'
}

interface UseChannelQuickModeDeps {
  props: ChannelModalProps
  form: ChannelFormState
  emit: ChannelModalEmit
  isEditing: ComputedRef<boolean>
  serviceTypeOptions: ComputedRef<Array<{ title: string; value: string }>>
  isImagesProtocolValid: ComputedRef<boolean>
  poolsLoading: Ref<boolean>
  poolLoadError: Ref<string>
  baseUrlsText: Ref<string>
  submitError: Ref<string>
}

export function useChannelQuickMode(deps: UseChannelQuickModeDeps) {
  const { props, form, emit, isEditing, serviceTypeOptions, isImagesProtocolValid, poolsLoading, poolLoadError, baseUrlsText, submitError } = deps

  // 模式切换: 快速添加 vs 详细表单
  const isQuickMode = ref(true)
  const providerDrawerOpen = ref(false)
  const quickPresetEndpoint = ref<ChannelPresetEndpoint>()

  const quickDraft = useQuickChannelDraft()
  const { quickInput, quickChannelName, detectedBaseUrl, detectedBaseUrls, detectedApiKeys, detectedChannelName, detectedServiceType, generatedChannelName } = quickDraft

  // Embeddings / Decisions 只接受 OpenAI 兼容上游，不允许从快速输入推断服务类型。
  const isFixedOpenAIProtocol = () => props.channelType === 'embeddings' || props.channelType === 'decisions'

  const quickTransferValues = (): QuickTransferValues => ({
    urls: detectedBaseUrls.value.length ? detectedBaseUrls.value.join('\n') : detectedBaseUrl.value,
    keys: JSON.stringify(detectedApiKeys.value),
    name: generatedChannelName.value,
    serviceType: isFixedOpenAIProtocol() ? 'openai' as const : detectedServiceType.value || getDefaultServiceTypeValue()
  })
  const quickValuesBeforeReturn = ref<QuickTransferValues | null>(null)

  // 返回详细模式时，只同步本次在快速模式中改变的字段，保留详细草稿的其余编辑。
  const toggleMode = () => {
    if (props.saving || props.copySource) return
    providerDrawerOpen.value = false
    if (isQuickMode.value) {
      const next = quickTransferValues()
      if (next.urls && next.urls !== quickValuesBeforeReturn.value?.urls) {
        form.baseUrl = detectedBaseUrls.value[0] || detectedBaseUrl.value
        form.baseUrls = [...detectedBaseUrls.value]
        baseUrlsText.value = next.urls
      }
      if (detectedApiKeys.value.length > 0 && next.keys !== quickValuesBeforeReturn.value?.keys) {
        form.apiKeys = [...detectedApiKeys.value]
      }
      if (next.name && next.name !== quickValuesBeforeReturn.value?.name) {
        form.name = next.name
      }
      if (props.channelType !== 'images' && next.serviceType !== quickValuesBeforeReturn.value?.serviceType) {
        form.serviceType = next.serviceType
      }
    } else {
      quickValuesBeforeReturn.value = quickTransferValues()
    }
    isQuickMode.value = !isQuickMode.value
  }

  // 解析快速输入内容
  const parseQuickInput = (value?: string) => {
    // 组件 v-model 与 update 事件可能同批触发，显式接收新值避免解析到上一次输入。
    if (typeof value === 'string') quickInput.value = value
    quickDraft.parse(form.useFullUrl)
    const preset = quickPresetEndpoint.value
    if (preset && !detectedServiceType.value && detectedBaseUrl.value === preset.url) {
      detectedServiceType.value = preset.serviceType
    }
    if (props.channelType === 'images' && detectedServiceType.value && isImagesServiceType(detectedServiceType.value)) {
      form.serviceType = detectedServiceType.value
    }
    if (props.draftPreset && detectedServiceType.value && serviceTypeOptions.value.some(option => option.value === detectedServiceType.value)) {
      form.serviceType = detectedServiceType.value
    }
  }

  // 获取默认服务类型值
  const getDefaultServiceTypeValue = (): 'openai' | 'gemini' | 'claude' | 'responses' | 'chat' => {
    if (props.channelType === 'gemini') {
      return 'gemini'
    }
    if (props.channelType === 'responses') {
      return 'responses'
    }
    if (props.channelType === 'chat' || props.channelType === 'images' || isFixedOpenAIProtocol()) {
      return 'openai'
    }
    return 'claude'
  }

  // 快速模式的预览和提交使用同一协议，避免界面只显示入口默认值。
  const quickServiceType = computed(() => {
    if (isFixedOpenAIProtocol()) return 'openai'
    if (props.channelType === 'images') return form.serviceType
    if (props.draftPreset && form.serviceType) return form.serviceType
    return detectedServiceType.value || getDefaultServiceTypeValue()
  })

  // 快速模式表单验证：公用辅助池渠道不依赖常规分组加载，避免分组异常挡住快速创建。
  const isQuickFormValid = computed(() => {
    const poolReady = !!props.draftPreset || (!poolsLoading.value && !poolLoadError.value)
    const summaryValid = props.draftPreset !== 'summary' || form.compaction.summaryModel.trim().length > 0
    return poolReady && detectedBaseUrls.value.length > 0 && detectedApiKeys.value.length > 0 && isImagesProtocolValid.value && summaryValid && (
      props.channelType !== 'images' || !validateImagesOutputSettings(form)
    )
  })

  // 处理快速添加提交
  const handleQuickSubmit = () => {
    if (props.saving || props.copySource) return
    if (!isQuickFormValid.value) return

    const isVisionPreset = props.draftPreset === 'vision'
    const isSummaryPreset = props.draftPreset === 'summary'
    const channelData = {
      maxConcurrency: 5,
      maxBranchConcurrency: DEFAULT_BRANCH_CONCURRENCY,
      clientIdentityMode: form.clientIdentityMode,
      name: generatedChannelName.value,
      website: form.website,
      serviceType: quickServiceType.value as Channel['serviceType'],
      responsesModel: props.channelType === 'images' && form.serviceType === 'responses' ? form.responsesModel.trim() : '',
      ...(props.channelType === 'images' ? buildImagesOutputSettings(form) : {}),
      embeddingsDimensions: props.channelType === 'embeddings' ? EMBEDDINGS_DIMENSIONS_DEFAULT : 0,
      baseUrl: detectedBaseUrl.value,
      baseUrls: detectedBaseUrls.value,
      useFullUrl: form.useFullUrl,
      apiKeys: detectedApiKeys.value,
      modelMapping: {},
      defaultModel: '',
      poolId: form.poolId,
      visionCapable: isVisionPreset ? true : isSummaryPreset ? false : props.channelType === 'responses',
      excludeFromConversation: isVisionPreset || isSummaryPreset,
      visionLayerEnabled: false,
      disablePromptCacheKey: false,
      proxyMode: 'direct' as const,
      proxyUrl: '',
      ...(isSummaryPreset ? {
        compaction: {
          ...form.compaction,
          summaryCapable: true,
          summaryPool: false,
          summaryModel: form.compaction.summaryModel.trim()
        }
      } : {})
    }

    // 公用辅助池渠道不参与常规对话促销；常规渠道继续沿用快速创建后的促销设置。
    emit('save', channelData, { isQuickAdd: !isVisionPreset && !isSummaryPreset })
  }

  // 选择渠道商预设：把端点与身份写进草稿，并同步快速输入内容。
  const applyProviderPreset = (preset: ChannelPreset) => {
    if (props.saving || props.channel || props.copySource) return
    const endpoint = resolveChannelPreset(preset, props.channelType)
    if (!endpoint) {
      submitError.value = '当前入口暂不支持此渠道商的上游协议'
      return
    }
    // 详细模式修改过的密钥不能被快速模式中未变的旧输入覆盖。
    const quickChanged = !quickValuesBeforeReturn.value || quickTransferValues().keys !== quickValuesBeforeReturn.value.keys
    const keys = isQuickMode.value && quickChanged ? [...detectedApiKeys.value] : [...form.apiKeys]
    const name = isQuickMode.value ? quickChannelName.value.trim() || detectedChannelName.value || form.name : form.name
    form.name = name || preset.name
    form.serviceType = endpoint.serviceType
    form.useFullUrl = endpoint.useFullUrl
    form.website = preset.website
    form.baseUrl = endpoint.url
    form.baseUrls = []
    form.apiKeys = keys
    baseUrlsText.value = endpoint.url
    quickPresetEndpoint.value = endpoint
    quickChannelName.value = form.name
    quickInput.value = [endpoint.url, ...keys].join('\n')
    parseQuickInput()
    quickValuesBeforeReturn.value = null
    providerDrawerOpen.value = false
  }

  // 开关以“自动补全”表达，配置只记录是否使用完整地址，旧渠道默认保持开启。
  const autoCompleteUrl = computed({
    get: () => !form.useFullUrl,
    set: (enabled: boolean) => { form.useFullUrl = !enabled }
  })

  watch(() => form.useFullUrl, () => {
    if (!isEditing.value && isQuickMode.value) parseQuickInput()
  })

  const identityServiceType = computed(() => isQuickMode.value && !props.channel ? quickServiceType.value : form.serviceType)
  const supportsClientIdentity = computed(() => supportsChannelClientIdentity(props.channelType, identityServiceType.value))
  // 显式身份与上游协议解耦，可跨协议选择；仅「继承全局设置」仍按上游协议跟随对应全局开关。
  const clientIdentityFollowsClaude = computed(() => identityServiceType.value === 'claude')
  const clientIdentityModeItems = computed(() => [
    { title: `继承全局设置（${clientIdentityFollowsClaude.value ? 'Claude Code' : 'Codex'}）`, value: 'inherit' },
    { title: '不伪装（普通 API）', value: 'api' },
    { title: '伪装为 Claude Code', value: 'claude-code' },
    { title: '伪装为 Codex CLI', value: 'codex' }
  ])
  const clientIdentityHint = computed(() => clientIdentityFollowsClaude.value
    ? '显式选择与上游协议无关、无视全局开关；继承时跟随 Claude 伪装开关。跨协议伪装由上游自行判定。'
    : '显式选择与上游协议无关、无视全局开关；继承时跟随 Codex 伪装开关。跨协议伪装由上游自行判定。')

  return {
    isQuickMode,
    providerDrawerOpen,
    quickPresetEndpoint,
    quickValuesBeforeReturn,
    quickDraft,
    quickInput,
    quickChannelName,
    detectedBaseUrl,
    detectedBaseUrls,
    detectedApiKeys,
    detectedChannelName,
    generatedChannelName,
    quickServiceType,
    isQuickFormValid,
    getDefaultServiceTypeValue,
    parseQuickInput,
    toggleMode,
    handleQuickSubmit,
    applyProviderPreset,
    autoCompleteUrl,
    supportsClientIdentity,
    clientIdentityModeItems,
    clientIdentityHint
  }
}
