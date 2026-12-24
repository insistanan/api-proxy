// 快速输入模式编排：粘贴草稿解析、快速/详细模式往返、渠道商预设与快速提交。
import { computed, ref, watch, type ComputedRef, type Ref } from 'vue'
import { API_TAB_LABELS } from '@/features/channels/services/channel-api'
import type { Channel } from '@/types'
import { isImagesServiceType, validateImagesOutputSettings } from '@/features/channels/utils/imagesChannelProtocol'
import { supportsChannelClientIdentity, type ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { channelEditorOptions } from '@/features/channels/composables/useChannelModalOptions'
import { splitChannelBaseUrls } from '@/features/channels/composables/useChannelFormValidation'
import { useQuickChannelDraft } from '@/features/channels/composables/useQuickChannelDraft'
import {
  resolveChannelPreset,
  type ChannelPreset,
  type ChannelPresetEndpoint
} from '@/features/channels/utils/channelPresets'
import type { ChannelModalProps } from '@/features/channels/composables/channelModalTypes'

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
  saveQuickDraft: () => void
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
function useClientIdentityOptions({ props, form }: UseChannelQuickModeDeps) {
  const supportsClientIdentity = computed(() => supportsChannelClientIdentity(props.channelType))
  const clientIdentityModeItems = computed(() => [...CLIENT_IDENTITY_MODE_ITEMS])
  const clientIdentityHint = computed(() => {
    if (form.clientIdentityMode !== 'inherit') return '仅此渠道使用所选身份，不随入口设置变化。'
    return props.channelType === 'gemini'
      ? '继承 Gemini 入口固定的 Antigravity CLI 身份。'
      : `继承「设置 → 客户端伪装」中的 ${API_TAB_LABELS[props.channelType]} 入口身份。`
  })
  return { supportsClientIdentity, clientIdentityModeItems, clientIdentityHint }
}

function parseQuickChannelInput(
  deps: Pick<UseChannelQuickModeDeps, 'props' | 'form' | 'serviceTypeOptions'>,
  quickDraft: ReturnType<typeof useQuickChannelDraft>,
  preset: ChannelPresetEndpoint | undefined,
  value?: string
) {
  // 组件 v-model 与 update 事件可能同批触发，显式接收新值避免解析到上一次输入。
  if (typeof value === 'string') quickDraft.quickInput.value = value
  quickDraft.parse(deps.form.useFullUrl)
  if (preset && !quickDraft.detectedServiceType.value && quickDraft.detectedBaseUrl.value === preset.url) {
    quickDraft.detectedServiceType.value = preset.serviceType
  }
  const detected = quickDraft.detectedServiceType.value
  if (!detected) return
  const matchesImages = deps.props.channelType === 'images' && isImagesServiceType(detected)
  const matchesPreset =
    deps.props.draftPreset && deps.serviceTypeOptions.value.some(option => option.value === detected)
  if (matchesImages || matchesPreset) deps.form.serviceType = detected
}

function applyPresetToChannelDraft(
  preset: ChannelPreset,
  endpoint: ChannelPresetEndpoint,
  form: UseChannelQuickModeDeps['form'],
  keys: string[],
  name: string
) {
  Object.assign(form, {
    name: name || preset.name,
    serviceType: endpoint.serviceType,
    useFullUrl: endpoint.useFullUrl,
    website: preset.website,
    baseUrl: endpoint.url,
    baseUrls: [],
    apiKeys: keys
  })
}

function syncQuickDraftFields(
  deps: Pick<UseChannelQuickModeDeps, 'form' | 'baseUrlsText'>,
  quickDraft: ReturnType<typeof useQuickChannelDraft>,
  next: QuickTransferValues,
  quickServiceType: Channel['serviceType'] | '',
  previous: QuickTransferValues | null
) {
  const { form, baseUrlsText } = deps
  if (next.urls && next.urls !== previous?.urls) {
    form.baseUrl = quickDraft.detectedBaseUrls.value[0] || quickDraft.detectedBaseUrl.value
    form.baseUrls = [...quickDraft.detectedBaseUrls.value]
    baseUrlsText.value = next.urls
  }
  if (next.keys !== previous?.keys && quickDraft.detectedApiKeys.value.length) {
    form.apiKeys = [...quickDraft.detectedApiKeys.value]
  }
  if (next.name !== previous?.name && quickDraft.generatedChannelName.value) {
    form.name = quickDraft.generatedChannelName.value
  }
  if (quickServiceType !== previous?.serviceType) form.serviceType = quickServiceType
}

export function useChannelQuickMode(deps: UseChannelQuickModeDeps) {
  const { props, form, saveQuickDraft, isEditing, isImagesProtocolValid, baseUrlsText } = deps

  // 模式切换: 快速添加 vs 详细表单
  const isQuickMode = ref(true)
  const providerDrawerOpen = ref(false)
  const quickPresetEndpoint = ref<ChannelPresetEndpoint>()
  const quickValuesBeforeReturn = ref<QuickTransferValues | null>(null)

  const quickDraft = useQuickChannelDraft()
  const {
    quickInput,
    quickChannelName,
    detectedBaseUrl,
    detectedBaseUrls,
    detectedApiKeys,
    detectedChannelName,
    detectedServiceType,
    generatedChannelName
  } = quickDraft

  // Embeddings / Decisions 只接受 OpenAI 兼容上游，不允许从快速输入推断服务类型。
  const isFixedOpenAIProtocol = computed(() => props.channelType === 'embeddings' || props.channelType === 'decisions')
  const getDefaultServiceTypeValue = () => channelEditorOptions(props.channelType).quickDefault
  const inferredServiceType = computed(() =>
    isFixedOpenAIProtocol.value ? 'openai' : detectedServiceType.value || getDefaultServiceTypeValue()
  )
  const quickTransferValues = computed<QuickTransferValues>(() => ({
    urls: detectedBaseUrls.value.length ? detectedBaseUrls.value.join('\n') : detectedBaseUrl.value,
    keys: JSON.stringify(detectedApiKeys.value),
    name: generatedChannelName.value,
    serviceType: inferredServiceType.value
  }))
  const quickChanged = (field: keyof QuickTransferValues) =>
    quickTransferValues.value[field] !== quickValuesBeforeReturn.value?.[field]
  // 预览与回填共用本次输入变更，未改字段继续使用详细草稿。
  const syncQuickDraft = () =>
    syncQuickDraftFields(
      deps,
      quickDraft,
      quickTransferValues.value,
      quickServiceType.value,
      quickValuesBeforeReturn.value
    )

  // 返回详细模式时，只同步本次在快速模式中改变的字段，保留详细草稿的其余编辑。
  const toggleMode = () => {
    if (props.saving || props.copySource) return
    providerDrawerOpen.value = false
    if (!isQuickMode.value) {
      quickValuesBeforeReturn.value = quickTransferValues.value
      isQuickMode.value = true
      return
    }

    syncQuickDraft()
    isQuickMode.value = false
  }

  // 解析快速输入内容
  const parseQuickInput = (value?: string) => parseQuickChannelInput(deps, quickDraft, quickPresetEndpoint.value, value)

  // 快速模式的预览和提交使用同一协议，避免界面只显示入口默认值。
  const quickServiceType = computed(() => {
    if (isFixedOpenAIProtocol.value) return inferredServiceType.value
    if (props.channelType === 'images' || (props.draftPreset && form.serviceType)) return form.serviceType
    if (!quickChanged('serviceType') && form.serviceType) return form.serviceType
    return inferredServiceType.value
  })

  const quickPreview = computed(() => ({
    urls: quickChanged('urls') ? detectedBaseUrls.value : splitChannelBaseUrls(baseUrlsText.value),
    keyCount: quickChanged('keys') ? detectedApiKeys.value.length : form.apiKeys.length,
    name: quickChanged('name') ? generatedChannelName.value : form.name.trim()
  }))

  // 快速模式表单验证：公用图片理解渠道不依赖常规分组加载，避免分组异常挡住快速创建。
  const isQuickFormValid = computed(() => {
    const poolReady = !!props.draftPreset || (!deps.poolsLoading.value && !deps.poolLoadError.value)
    return (
      poolReady &&
      quickPreview.value.urls.length > 0 &&
      quickPreview.value.keyCount > 0 &&
      !!quickPreview.value.name &&
      isImagesProtocolValid.value &&
      (props.channelType !== 'images' || !validateImagesOutputSettings(form))
    )
  })

  // 处理快速添加提交
  const handleQuickSubmit = () => {
    if (props.saving || props.copySource) return
    if (!isQuickFormValid.value) return

    syncQuickDraft()
    saveQuickDraft()
  }

  // 选择渠道商预设：把端点与身份写进草稿，并同步快速输入内容。
  const applyProviderPreset = (preset: ChannelPreset) => {
    if (props.saving || props.channel || props.copySource) return
    const endpoint = resolveChannelPreset(preset, props.channelType)
    if (!endpoint) {
      deps.submitError.value = '当前入口暂不支持此渠道商的上游协议'
      return
    }
    // 详细模式修改过的密钥不能被快速模式中未变的旧输入覆盖。
    const keys = [...(isQuickMode.value && quickChanged('keys') ? detectedApiKeys.value : form.apiKeys)]
    const name = isQuickMode.value ? quickChannelName.value.trim() || detectedChannelName.value || form.name : form.name
    applyPresetToChannelDraft(preset, endpoint, form, keys, name)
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
    set: (enabled: boolean) => {
      form.useFullUrl = !enabled
    }
  })

  watch(
    () => form.useFullUrl,
    () => {
      if (!isEditing.value && isQuickMode.value) parseQuickInput()
    }
  )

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
    quickPreview,
    isQuickFormValid,
    getDefaultServiceTypeValue,
    parseQuickInput,
    toggleMode,
    handleQuickSubmit,
    applyProviderPreset,
    autoCompleteUrl,
    ...useClientIdentityOptions(deps)
  }
}
