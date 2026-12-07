// 快速输入模式编排：粘贴草稿解析、快速/详细模式往返、渠道商预设与快速提交。
import { computed, ref, watch, type ComputedRef, type Ref } from 'vue'
import type { Channel } from '@/types'
import { DEFAULT_BRANCH_CONCURRENCY } from '@/features/channels/utils/branchConcurrency'
import { isImagesServiceType, validateImagesOutputSettings } from '@/features/channels/utils/imagesChannelProtocol'
import { EMBEDDINGS_DIMENSIONS_DEFAULT, supportsChannelClientIdentity, buildImagesOutputSettings, type ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { channelEditorOptions } from '@/features/channels/composables/useChannelModalOptions'
import { useQuickChannelDraft } from '@/features/channels/composables/useQuickChannelDraft'
import { resolveChannelPreset, type ChannelPreset, type ChannelPresetEndpoint } from '@/features/channels/utils/channelPresets'
import type { ChannelModalProps, ChannelModalEmit } from '@/features/channels/composables/useChannelModal'

/** 快速输入与详细表单之间往返同步的字段集合。 */
export interface QuickTransferValues {
  urls: string
  keys: string
  name: string
  serviceType: Channel['serviceType']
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

const CLIENT_IDENTITY_MODE_ITEMS = [
  { title: '继承全局设置（按入口协议）', value: 'inherit' },
  { title: '不伪装（普通 API）', value: 'api' },
  { title: '伪装为 Claude Code', value: 'claude-code' },
  { title: '伪装为 Codex CLI', value: 'codex' },
  { title: '伪装为 Antigravity', value: 'antigravity' },
  { title: '伪装为 OpenCode', value: 'opencode' }
]
const CLIENT_IDENTITY_HINT =
  '继承时使用设置页中该渠道所属入口协议（Messages / Responses / Chat / Gemini）选择的身份；显式选择与入口协议无关。伪装 Antigravity 时会同时清洗其它 Agent 的系统提示词指纹。'

interface QuickDetectedValues {
  name: string
  serviceType: Channel['serviceType']
  baseUrl: string
  baseUrls: string[]
  apiKeys: string[]
}

// 快速创建的渠道配置：连接信息取自快速输入，其余字段使用快速模式默认值。
function buildQuickChannelData(props: ChannelModalProps, form: ChannelFormState, detected: QuickDetectedValues) {
  const isVisionPreset = props.draftPreset === 'vision'
  return {
    maxConcurrency: 5,
    maxBranchConcurrency: DEFAULT_BRANCH_CONCURRENCY,
    clientIdentityMode: form.clientIdentityMode,
    name: detected.name,
    website: form.website,
    serviceType: detected.serviceType,
    responsesModel: props.channelType === 'images' && form.serviceType === 'responses' ? form.responsesModel.trim() : '',
    ...(props.channelType === 'images' ? buildImagesOutputSettings(form) : {}),
    embeddingsDimensions: props.channelType === 'embeddings' ? EMBEDDINGS_DIMENSIONS_DEFAULT : 0,
    baseUrl: detected.baseUrl,
    baseUrls: detected.baseUrls,
    useFullUrl: form.useFullUrl,
    apiKeys: detected.apiKeys,
    disabledBaseUrls: form.disabledBaseUrls.filter(url => (detected.baseUrls.length ? detected.baseUrls : [detected.baseUrl]).includes(url)),
    disabledApiKeys: form.disabledApiKeys.filter(key => detected.apiKeys.includes(key)),
    modelMapping: {},
    defaultModel: '',
    poolId: form.poolId,
    visionCapable: isVisionPreset || props.channelType === 'responses' || props.channelType === 'gemini',
    excludeFromConversation: isVisionPreset,
    visionLayerEnabled: false,
    disablePromptCacheKey: false,
    proxyMode: 'direct' as const,
    proxyUrl: ''
  }
}

interface QuickSyncDetected {
  baseUrl: string
  baseUrls: string[]
  apiKeys: string[]
}

// 只把本次在快速模式里改动过的字段回填到详细表单，保留详细草稿中未动过的编辑。
function syncQuickFieldsToForm(
  form: ChannelFormState,
  baseUrlsText: Ref<string>,
  channelType: ChannelModalProps['channelType'],
  next: QuickTransferValues,
  previous: QuickTransferValues | null,
  detected: QuickSyncDetected
) {
  if (next.urls && next.urls !== previous?.urls) {
    form.baseUrl = detected.baseUrls[0] || detected.baseUrl
    form.baseUrls = [...detected.baseUrls]
    baseUrlsText.value = next.urls
  }
  if (detected.apiKeys.length && next.keys !== previous?.keys) {
    form.apiKeys = [...detected.apiKeys]
  }
  if (next.name && next.name !== previous?.name) {
    form.name = next.name
  }
  if (channelType !== 'images' && next.serviceType !== previous?.serviceType) {
    form.serviceType = next.serviceType
  }
}

// 把选中的渠道商预设写入详细草稿与快速输入状态。
function applyPresetDraft(
  form: ChannelFormState,
  baseUrlsText: Ref<string>,
  quickPresetEndpoint: Ref<ChannelPresetEndpoint | undefined>,
  quickChannelName: Ref<string>,
  quickInput: Ref<string>,
  preset: ChannelPreset,
  endpoint: ChannelPresetEndpoint,
  keys: string[],
  name: string
) {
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
}

export function useChannelQuickMode(deps: UseChannelQuickModeDeps) {
  const { props, form, emit, isEditing, serviceTypeOptions, isImagesProtocolValid, poolsLoading, poolLoadError, baseUrlsText, submitError } = deps

  // 模式切换: 快速添加 vs 详细表单
  const isQuickMode = ref(true)
  const providerDrawerOpen = ref(false)
  const quickPresetEndpoint = ref<ChannelPresetEndpoint>()
  const quickValuesBeforeReturn = ref<QuickTransferValues | null>(null)

  const quickDraft = useQuickChannelDraft()
  const { quickInput, quickChannelName, detectedBaseUrl, detectedBaseUrls, detectedApiKeys, detectedChannelName, detectedServiceType, generatedChannelName } = quickDraft

  // Embeddings / Decisions 只接受 OpenAI 兼容上游，不允许从快速输入推断服务类型。
  const isFixedOpenAIProtocol = computed(() => props.channelType === 'embeddings' || props.channelType === 'decisions')
  const getDefaultServiceTypeValue = () => channelEditorOptions(props.channelType).quickDefault
  const inferredServiceType = computed(() => isFixedOpenAIProtocol.value ? 'openai' : detectedServiceType.value || getDefaultServiceTypeValue())
  const detectedKeySnapshot = computed(() => JSON.stringify(detectedApiKeys.value))
  const quickTransferValues = (): QuickTransferValues => ({
    urls: detectedBaseUrls.value.length ? detectedBaseUrls.value.join('\n') : detectedBaseUrl.value,
    keys: detectedKeySnapshot.value,
    name: generatedChannelName.value,
    serviceType: inferredServiceType.value
  })

  // 返回详细模式时，只同步本次在快速模式中改变的字段，保留详细草稿的其余编辑。
  const toggleMode = () => {
    if (props.saving || props.copySource) return
    providerDrawerOpen.value = false
    if (!isQuickMode.value) {
      quickValuesBeforeReturn.value = quickTransferValues()
      isQuickMode.value = true
      return
    }

    const previous = quickValuesBeforeReturn.value
    const next = quickTransferValues()
    syncQuickFieldsToForm(form, baseUrlsText, props.channelType, next, previous, {
      baseUrl: detectedBaseUrl.value,
      baseUrls: detectedBaseUrls.value,
      apiKeys: detectedApiKeys.value
    })
    isQuickMode.value = false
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
    const detected = detectedServiceType.value
    if (!detected) return
    const matchesImages = props.channelType === 'images' && isImagesServiceType(detected)
    const matchesPreset = props.draftPreset && serviceTypeOptions.value.some(option => option.value === detected)
    if (matchesImages || matchesPreset) form.serviceType = detected
  }

  // 快速模式的预览和提交使用同一协议，避免界面只显示入口默认值。
  const quickServiceType = computed(() => {
    if (isFixedOpenAIProtocol.value) return inferredServiceType.value
    if (props.channelType === 'images' || (props.draftPreset && form.serviceType)) return form.serviceType
    return inferredServiceType.value
  })

  // 快速模式表单验证：公用图片理解渠道不依赖常规分组加载，避免分组异常挡住快速创建。
  const isQuickFormValid = computed(() => {
    const poolReady = !!props.draftPreset || (!poolsLoading.value && !poolLoadError.value)
    return poolReady && detectedBaseUrls.value.length > 0 && detectedApiKeys.value.length > 0 && isImagesProtocolValid.value && (
      props.channelType !== 'images' || !validateImagesOutputSettings(form)
    )
  })

  // 处理快速添加提交
  const handleQuickSubmit = () => {
    if (props.saving || props.copySource) return
    if (!isQuickFormValid.value) return

    const isVisionPreset = props.draftPreset === 'vision'
    const channelData = buildQuickChannelData(props, form, {
      name: generatedChannelName.value,
      serviceType: quickServiceType.value as Channel['serviceType'],
      baseUrl: detectedBaseUrl.value,
      baseUrls: detectedBaseUrls.value,
      apiKeys: detectedApiKeys.value
    })

    // 公用图片理解渠道不参与常规对话促销；常规渠道继续沿用快速创建后的促销设置。
    emit('save', channelData, { isQuickAdd: !isVisionPreset })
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
    const quickChanged = detectedKeySnapshot.value !== quickValuesBeforeReturn.value?.keys
    const keys = isQuickMode.value && quickChanged ? [...detectedApiKeys.value] : [...form.apiKeys]
    const name = isQuickMode.value ? quickChannelName.value.trim() || detectedChannelName.value || form.name : form.name
    applyPresetDraft(form, baseUrlsText, quickPresetEndpoint, quickChannelName, quickInput, preset, endpoint, keys, name)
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

  const supportsClientIdentity = computed(() => supportsChannelClientIdentity(props.channelType))
  // 继承身份按入口协议读取设置页配置；显式身份可跨上游协议生效。
  const clientIdentityModeItems = computed(() => [...CLIENT_IDENTITY_MODE_ITEMS])
  const clientIdentityHint = computed(() => CLIENT_IDENTITY_HINT)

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
