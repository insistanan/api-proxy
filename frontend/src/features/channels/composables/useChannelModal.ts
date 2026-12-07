// 渠道弹窗编排入口：连接独立草稿、快速输入和模型探测，管理校验、提交与关闭。
// 职责拆分在同目录的组合式函数中；本文件负责组装切片、协议草稿缓存与弹窗级联动。
import { ref, reactive, computed, watch, onMounted, onUnmounted, toRaw } from 'vue'
import type { Channel } from '@/types'
import { imagesProtocolLabel, isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'
import { DEFAULT_CUSTOM_PROXY_URL, useChannelEditor, type ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { applyVisionChannelPreset, type ChannelDraftPreset } from '@/features/channels/utils/channelDraftPreset'
import { isConversationProtocol, type ApiTab } from '@/features/channels/services/channel-api'
import type { ChannelPresetEndpoint } from '@/features/channels/utils/channelPresets'
import { useChannelModels } from '@/features/channels/composables/useChannelModels'
import { useChannelModalOptions } from '@/features/channels/composables/useChannelModalOptions'
import { splitChannelBaseUrls, useChannelFormValidation } from '@/features/channels/composables/useChannelFormValidation'
import { useChannelApiKeys } from '@/features/channels/composables/useChannelApiKeys'
import { useChannelImagesForm } from '@/features/channels/composables/useChannelImagesForm'
import { useChannelExtraParamsForm } from '@/features/channels/composables/useChannelExtraParamsForm'
import { useChannelModalResources } from '@/features/channels/composables/useChannelModalResources'
import { useChannelQuickMode, type QuickTransferValues } from '@/features/channels/composables/useChannelQuickMode'
import { useChannelModalSubmit } from '@/features/channels/composables/useChannelModalSubmit'

export interface ChannelModalProps {
  show: boolean
  saving?: boolean
  channel?: Channel | null
  copySource?: Channel | null
  copySourceType?: ApiTab
  channelType: ApiTab
  initialPoolId?: string
  allowProtocolChange?: boolean
  draftPreset?: ChannelDraftPreset | null
}

export interface ChannelModalEmit {
  (event: 'update:show', value: boolean): void
  (event: 'save', channel: Omit<Channel, 'id' | 'index' | 'latency'>, options?: { isQuickAdd?: boolean }): void
}

interface VisionLayerSources {
  visionChannelOptions: { value: Array<{ value: string }> }
  visionChannelsLoading: { value: boolean }
  visionChannelsError: { value: unknown }
}

// 识图能力与识图层互斥；分组或候选变化后清掉已失效的识图层渠道。须在 setup 中同步调用。
function watchVisionLayerFields(props: ChannelModalProps, form: ChannelFormState, sources: VisionLayerSources, currentDraftType: () => ApiTab | null) {
  const { visionChannelOptions, visionChannelsLoading, visionChannelsError } = sources
  watch(() => form.visionCapable, enabled => {
    if (enabled) {
      form.visionLayerEnabled = false
      form.visionLayerChannelId = ''
      form.visionLayerModel = ''
    }
  })

  watch([() => form.poolId, () => visionChannelOptions.value, () => visionChannelsLoading.value], () => {
    if ((props.copySource || props.allowProtocolChange) && currentDraftType() !== props.channelType) return
    if (visionChannelsLoading.value || visionChannelsError.value) return
    if (form.visionLayerChannelId && !visionChannelOptions.value.some(option => option.value === form.visionLayerChannelId)) {
      form.visionLayerChannelId = ''
    }
  })

  watch(() => form.visionLayerEnabled, enabled => {
    if (enabled) {
      form.visionCapable = false
    } else {
      form.visionLayerChannelId = ''
      form.visionLayerModel = ''
    }
  })
}

// ESC 先关闭渠道商抽屉，再关闭弹窗；卸载时移除监听并清理复制提示计时器。
function useModalEscape(props: ChannelModalProps, providerDrawerOpen: { value: boolean }, handleCancel: () => void, clearCopyTimer: () => void) {
  const handleKeydown = (event: Event) => {
    const keyboardEvent = event as KeyboardEvent
    if (keyboardEvent.key === 'Escape' && props.show) {
      if (providerDrawerOpen.value) {
        providerDrawerOpen.value = false
        return
      }
      handleCancel()
    }
  }

  onMounted(() => {
    document.addEventListener('keydown', handleKeydown)
  })

  onUnmounted(() => {
    document.removeEventListener('keydown', handleKeydown)
    clearCopyTimer()
  })
}

interface ProtocolDraftDeps {
  props: ChannelModalProps
  form: ChannelFormState
  baseUrlsText: { value: string }
  quickInput: { value: string }
  quickChannelName: { value: string }
  quickPresetEndpoint: { value: ChannelPresetEndpoint | undefined }
  quickValuesBeforeReturn: { value: QuickTransferValues | null }
  isQuickMode: { value: boolean }
  detailedSections: { compatibility: boolean }
  serviceTypeOptions: { value: Array<{ value: string }> }
  parseQuickInput: () => void
  loadChannelCopy: ReturnType<typeof useChannelEditor>['loadChannelCopy']
  getDefaultServiceTypeValue: () => Channel['serviceType']
  resetForm: () => void
}

// 协议切换草稿缓存：保存本次会话各协议下的编辑，返回时恢复；无缓存时按复制来源或预设初始化。
function createProtocolDrafts(deps: ProtocolDraftDeps) {
  const { props, form, baseUrlsText, quickInput, quickChannelName, quickPresetEndpoint, quickValuesBeforeReturn, isQuickMode } = deps
  const protocolDrafts = new Map<ApiTab, {
    form: ChannelFormState
    baseUrlsText: string
    quickInput: string
    quickChannelName: string
    quickMode: boolean
    presetEndpoint?: ChannelPresetEndpoint
    quickValues: QuickTransferValues | null
  }>()
  let draftType: ApiTab | null = null

  const load = () => {
    deps.resetForm()
    const cached = protocolDrafts.get(props.channelType)
    if (cached) {
      Object.assign(form, cached.form)
      baseUrlsText.value = cached.baseUrlsText
      quickInput.value = cached.quickInput
      quickChannelName.value = cached.quickChannelName
      quickPresetEndpoint.value = cached.presetEndpoint
      quickValuesBeforeReturn.value = cached.quickValues
      isQuickMode.value = cached.quickMode
      deps.parseQuickInput()
      form.serviceType = cached.form.serviceType
    } else if (props.copySource) {
      deps.loadChannelCopy(props.copySource, props.copySourceType ?? props.channelType)
      // 旧配置中的 Chat 别名与 OpenAI 兼容类型等价。
      if (form.serviceType === 'chat') form.serviceType = 'openai'
      const supported = props.channelType === 'images'
        ? isImagesServiceType(form.serviceType)
        : deps.serviceTypeOptions.value.some(option => option.value === form.serviceType)
      if (!supported) form.serviceType = ''
      baseUrlsText.value = form.baseUrls.length ? form.baseUrls.join('\n') : form.baseUrl
      isQuickMode.value = false
    } else {
      isQuickMode.value = true
      // 从公用池的新建入口进入时保持默认快速模式，同时把渠道身份写进草稿，
      // 切到详细配置或直接快速提交都会带上对应池的身份。
      if (props.draftPreset) {
        applyVisionChannelPreset(form)
        if (!form.serviceType) form.serviceType = deps.getDefaultServiceTypeValue()
        deps.detailedSections.compatibility = true
      }
    }
    draftType = props.channelType
  }

  const save = (kind: ApiTab) => {
    protocolDrafts.set(kind, {
      form: globalThis.structuredClone(toRaw(form)),
      baseUrlsText: baseUrlsText.value,
      quickInput: quickInput.value,
      quickChannelName: quickChannelName.value,
      quickMode: isQuickMode.value,
      presetEndpoint: quickPresetEndpoint.value,
      quickValues: quickValuesBeforeReturn.value
    })
  }

  return {
    load,
    save,
    clear: () => protocolDrafts.clear(),
    currentType: () => draftType,
    resetType: () => { draftType = null }
  }
}

interface ModalLifecycleDeps {
  props: ChannelModalProps
  providerDrawerOpen: { value: boolean }
  isQuickMode: { value: boolean }
  imagesExtraParamsError: { value: string }
  extraParamsError: { value: string }
  imagesOutputError: { value: string }
  drafts: ReturnType<typeof createProtocolDrafts>
  resetKeyFeedback: () => void
  loadChannelData: (channel: Channel) => void
  loadProtocolResources: () => void
}

// 监听弹窗显隐、协议切换与目标渠道变更，统一协调草稿恢复和依赖资源加载。须在 setup 中同步调用。
function watchModalLifecycle(deps: ModalLifecycleDeps) {
  const { props, providerDrawerOpen, isQuickMode, imagesExtraParamsError, extraParamsError, imagesOutputError, drafts } = deps

  watch(() => props.show, show => {
    drafts.clear()
    if (!show) {
      providerDrawerOpen.value = false
      drafts.resetType()
      return
    }

    deps.resetKeyFeedback()
    imagesExtraParamsError.value = ''
    extraParamsError.value = ''
    imagesOutputError.value = ''
    if (props.channel) {
      isQuickMode.value = false
      deps.loadChannelData(props.channel)
    } else {
      drafts.load()
    }
    deps.loadProtocolResources()
  }, { immediate: true })

  watch(() => props.channelType, (_kind, previousKind) => {
    if (!props.show || props.channel || (!props.copySource && !props.allowProtocolChange) || drafts.currentType() !== previousKind) return
    drafts.save(previousKind)
    drafts.load()
    deps.loadProtocolResources()
  })

  watch(
    () => props.channel,
    newChannel => {
      if (newChannel && props.show) {
        deps.loadChannelData(newChannel)
      }
    }
  )
}

export function useChannelModal(props: ChannelModalProps, emit: ChannelModalEmit) {
  // 表单引用
  const formRef = ref()
  const detailedSections = reactive({ connection: false, identity: false, compatibility: false, advanced: false })
  const submitError = ref('')
  // 从公用池入口进入时保留预设标记，供详细表单切换到精简布局。
  const draftPreset = computed(() => props.draftPreset ?? null)
  const isEditing = computed(() => !!props.channel)

  const { form, resetForm: resetFormDraft, loadChannelData: loadChannelDataDraft, loadChannelCopy, buildPayload } = useChannelEditor(() => props.channelType)

  // 多 BaseURL 文本输入（独立变量，保留用户输入的换行）
  const baseUrlsText = ref('')

  // 监听 baseUrlsText 变化，同步到 form（仅做基本同步，不修改用户输入）
  watch(baseUrlsText, val => {
    const urls = splitChannelBaseUrls(val)
    form.baseUrl = urls[0] ?? ''
    form.baseUrls = urls.length > 1 ? urls : []
  })

  const {
    serviceTypeOptions, configuredModelOptions, modelSuggestionsError,
    channelStatusOptions, proxyModeOptions, protocolLabel
  } = useChannelModalOptions(props)

  const {
    visionChannelsError, visionChannelsLoading, poolsLoading, poolLoadError,
    poolOptions, visionChannelOptions, visionLayerChannelError,
    loadVisionChannels, loadPools, resetResourceState
  } = useChannelModalResources({ props, form, protocolLabel })

  const { rules, isFormValid, isImagesProtocolValid } = useChannelFormValidation({ props, form, poolsLoading, poolLoadError })

  const {
    isQuickMode, providerDrawerOpen, quickPresetEndpoint, quickValuesBeforeReturn, quickDraft,
    quickInput, quickChannelName, detectedBaseUrl, detectedBaseUrls, detectedApiKeys, detectedChannelName, generatedChannelName,
    quickServiceType, isQuickFormValid, getDefaultServiceTypeValue, parseQuickInput, toggleMode, handleQuickSubmit,
    applyProviderPreset, autoCompleteUrl, supportsClientIdentity, clientIdentityModeItems, clientIdentityHint
  } = useChannelQuickMode({
    props, form, emit, isEditing, serviceTypeOptions, isImagesProtocolValid,
    poolsLoading, poolLoadError, baseUrlsText, submitError
  })

  const {
    originalKeyMap, newApiKey, apiKeyError, copyNotice, duplicateKeyIndex, copiedKeyIndex,
    addApiKey, handleApiKeyInput, removeApiKey, moveApiKeyToTop, moveApiKeyToBottom, copyApiKey, maskApiKey,
    resetKeyFeedback, clearCopyTimer
  } = useChannelApiKeys(form)

  const { imagesExtraParamsError, imagesOutputError, isNativeSpecialOutput, addImagesExtraParam, removeImagesExtraParam } = useChannelImagesForm(form)
  const { extraParamsError, addExtraParam, removeExtraParam } = useChannelExtraParamsForm(form)

  const {
    targetModelOptions,
    fetchingModels,
    fetchModelsError,
    targetChannelOptions,
    mappingTargetChannelsError,
    clearModelCandidates,
    targetModelsByChannel,
    keyModelsStatus,
    handleFetchModels,
    loadMappingTargetChannels
  } = useChannelModels(props, form, isQuickMode, quickDraft)

  const { handleSubmit } = useChannelModalSubmit({
    props, formRef, form, emit, isEditing, isFormValid, apiKeyError, submitError, detailedSections,
    imagesOutputError, imagesExtraParamsError, extraParamsError, buildPayload
  })

  const drafts = createProtocolDrafts({
    props, form, baseUrlsText, quickInput, quickChannelName, quickPresetEndpoint, quickValuesBeforeReturn, isQuickMode,
    detailedSections, serviceTypeOptions, parseQuickInput, loadChannelCopy, getDefaultServiceTypeValue, resetForm: () => resetForm()
  })

  const resetFormFeedback = () => {
    submitError.value = ''
    Object.assign(detailedSections, { connection: false, identity: false, compatibility: false, advanced: false })
    quickValuesBeforeReturn.value = null
  }

  const resetForm = () => {
    resetFormDraft()
    form.poolId = props.initialPoolId ?? 'default'
    resetFormFeedback()
    providerDrawerOpen.value = false
    quickPresetEndpoint.value = undefined
    newApiKey.value = ''
    baseUrlsText.value = ''
    originalKeyMap.value.clear()
    apiKeyError.value = ''
    duplicateKeyIndex.value = -1
    clearModelCandidates()
    quickDraft.reset()
  }

  const loadChannelData = (channel: Channel) => {
    loadChannelDataDraft(channel)
    resetFormFeedback()
    baseUrlsText.value = channel.baseUrls?.length ? channel.baseUrls.join('\n') : channel.baseUrl || ''
    originalKeyMap.value.clear()
    clearModelCandidates()
  }

  // 切到独立代理时填入真实默认地址，避免输入框只靠占位提示且校验立即报错。
  const handleProxyModeChange = (mode: string) => {
    if (mode === 'custom' && !form.proxyUrl.trim()) form.proxyUrl = DEFAULT_CUSTOM_PROXY_URL
  }

  watchVisionLayerFields(props, form, { visionChannelOptions, visionChannelsLoading, visionChannelsError }, drafts.currentType)

  const handleCancel = () => {
    if (props.saving) return
    emit('update:show', false)
    resetForm()
  }

  const loadProtocolResources = () => {
    resetResourceState()
    if (isConversationProtocol(props.channelType)) void loadVisionChannels()
    void loadPools()
    void loadMappingTargetChannels()
  }

  watchModalLifecycle({
    props,
    providerDrawerOpen,
    isQuickMode,
    imagesExtraParamsError,
    extraParamsError,
    imagesOutputError,
    drafts,
    resetKeyFeedback,
    loadChannelData,
    loadProtocolResources
  })

  useModalEscape(props, providerDrawerOpen, handleCancel, clearCopyTimer)

  return {
    formRef, detailedSections, submitError, isQuickMode, draftPreset, providerDrawerOpen, applyProviderPreset,
    supportsClientIdentity, clientIdentityModeItems, clientIdentityHint, toggleMode, parseQuickInput, quickServiceType,
    isQuickFormValid, handleQuickSubmit, serviceTypeOptions, configuredModelOptions, modelSuggestionsError, autoCompleteUrl,
    imagesExtraParamsError, imagesOutputError, isNativeSpecialOutput, addImagesExtraParam, removeImagesExtraParam,
    extraParamsError, addExtraParam, removeExtraParam,
    addApiKey, channelStatusOptions, proxyModeOptions, handleProxyModeChange, baseUrlsText, newApiKey, apiKeyError,
    copyNotice, duplicateKeyIndex, handleApiKeyInput, copiedKeyIndex, rules, isEditing, visionChannelsLoading,
    poolsLoading, poolLoadError, poolOptions, visionChannelOptions, visionLayerChannelError, maskApiKey, removeApiKey,
    moveApiKeyToTop, moveApiKeyToBottom, copyApiKey, handleSubmit, handleCancel, quickInput, quickChannelName,
    detectedBaseUrls, detectedApiKeys, detectedChannelName, generatedChannelName, form, targetModelOptions,
    fetchingModels, fetchModelsError, targetChannelOptions, mappingTargetChannelsError, targetModelsByChannel,
    keyModelsStatus, handleFetchModels, imagesProtocolLabel, detectedBaseUrl,
    channel: computed(() => props.channel),
    channelType: computed(() => props.channelType),
    saving: computed(() => props.saving)
  }
}
