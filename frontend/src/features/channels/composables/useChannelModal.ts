// 渠道弹窗编排入口：连接独立草稿、快速输入和模型探测，管理校验、提交与关闭。
// 职责拆分在同目录的组合式函数中；本文件负责组装切片、协议草稿缓存与弹窗级联动。
import { ref, reactive, computed, watch, onMounted, onUnmounted, toRaw } from 'vue'
import type { Channel } from '@/api'
import { imagesProtocolLabel, isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'
import { DEFAULT_CUSTOM_PROXY_URL, useChannelEditor, type ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { applyChannelDraftPreset, type ChannelDraftPreset } from '@/features/channels/utils/channelDraftPreset'
import { isConversationProtocol, type ApiTab } from '@/features/channels/services/channel-api'
import type { ChannelPresetEndpoint } from '@/features/channels/utils/channelPresets'
import { useChannelModels } from '@/features/channels/composables/useChannelModels'
import { useChannelModalOptions } from '@/features/channels/composables/useChannelModalOptions'
import { useChannelFormValidation } from '@/features/channels/composables/useChannelFormValidation'
import { useChannelApiKeys } from '@/features/channels/composables/useChannelApiKeys'
import { useChannelImagesForm } from '@/features/channels/composables/useChannelImagesForm'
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

export function useChannelModal(props: ChannelModalProps, emit: ChannelModalEmit) {
  // 表单引用
  const formRef = ref()
  const detailedSections = reactive({ connection: false, identity: false, compatibility: false, advanced: false })
  const submitError = ref('')
  // 从公用池入口进入时保留预设标记，供详细表单切换到精简布局。
  const draftPreset = computed(() => props.draftPreset ?? null)
  const isEditing = computed(() => !!props.channel)

  // 表单草稿经 useChannelEditor（R5，方案 8.1）：草稿独立于 store，取消不落盘。
  const { form, resetForm: resetFormDraft, loadChannelData: loadChannelDataDraft, loadChannelCopy, buildPayload } = useChannelEditor(() => props.channelType)

  // 多 BaseURL 文本输入（独立变量，保留用户输入的换行）
  const baseUrlsText = ref('')

  // 监听 baseUrlsText 变化，同步到 form（仅做基本同步，不修改用户输入）
  watch(baseUrlsText, val => {
    const urls = val
      .split('\n')
      .map(s => s.trim())
      .filter(Boolean)
    if (urls.length === 0) {
      form.baseUrl = ''
      form.baseUrls = []
    } else if (urls.length === 1) {
      form.baseUrl = urls[0]
      form.baseUrls = []
    } else {
      form.baseUrl = urls[0]
      form.baseUrls = urls
    }
  })

  const {
    serviceTypeOptions, sourceModelOptions, targetModelPlaceholder,
    channelStatusOptions, proxyModeOptions, protocolLabel
  } = useChannelModalOptions(props)

  const {
    visionChannelsError, visionChannelsLoading, poolsLoading, poolLoadError,
    poolOptions, visionChannelOptions, visionLayerChannelError,
    loadVisionChannels, loadPools, resetResourceState
  } = useChannelModalResources({ props, form, protocolLabel })

  const { errors, rules, isFormValid, isImagesProtocolValid } = useChannelFormValidation({ props, form, poolsLoading, poolLoadError })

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

  const {
    targetModelOptions,
    fetchingModels,
    fetchModelsError,
    targetChannelOptions,
    mappingTargetChannelsError,
    targetChannelModelOptions,
    targetChannelModelStatus,
    targetModelOptionsByChannel,
    targetStatusByChannel,
    keyModelsStatus,
    handleFetchModels,
    loadMappingTargetChannels
  } = useChannelModels(props, form, isQuickMode, quickDraft, quickServiceType)

  const { handleSubmit } = useChannelModalSubmit({
    props, formRef, form, emit, isEditing, isFormValid, apiKeyError, submitError, detailedSections,
    imagesOutputError, imagesExtraParamsError, buildPayload
  })

  // 协议切换草稿缓存：保存本次会话各协议下的编辑，返回时恢复。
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

  const loadProtocolDraft = () => {
    resetForm()
    const cached = protocolDrafts.get(props.channelType)
    if (cached) {
      Object.assign(form, cached.form)
      baseUrlsText.value = cached.baseUrlsText
      quickInput.value = cached.quickInput
      quickChannelName.value = cached.quickChannelName
      quickPresetEndpoint.value = cached.presetEndpoint
      quickValuesBeforeReturn.value = cached.quickValues
      isQuickMode.value = cached.quickMode
      parseQuickInput()
      form.serviceType = cached.form.serviceType
    } else if (props.copySource) {
      loadChannelCopy(props.copySource, props.copySourceType ?? props.channelType)
      // 旧配置中的 Chat 别名与 OpenAI 兼容类型等价。
      if (form.serviceType === 'chat') form.serviceType = 'openai'
      const supported = props.channelType === 'images'
        ? isImagesServiceType(form.serviceType)
        : serviceTypeOptions.value.some(option => option.value === form.serviceType)
      if (!supported) form.serviceType = ''
      baseUrlsText.value = form.baseUrls.length ? form.baseUrls.join('\n') : form.baseUrl
      isQuickMode.value = false
    } else {
      isQuickMode.value = true
      // 从公用池的新建入口进入时保持默认快速模式，同时把渠道身份写进草稿，
      // 切到详细配置或直接快速提交都会带上对应池的身份。
      if (props.draftPreset) {
        applyChannelDraftPreset(form, props.draftPreset)
        if (!form.serviceType) form.serviceType = getDefaultServiceTypeValue()
        detailedSections.compatibility = props.draftPreset === 'vision'
      }
    }
    draftType = props.channelType
  }

  // resetForm：草稿重置 + 组件内 UI 状态（错误提示、模型缓存、快速添加输入）清理。
  const resetForm = () => {
    resetFormDraft()
    form.poolId = props.initialPoolId ?? 'default'
    submitError.value = ''
    Object.assign(detailedSections, { connection: false, identity: false, compatibility: false, advanced: false })
    quickValuesBeforeReturn.value = null
    providerDrawerOpen.value = false
    quickPresetEndpoint.value = undefined
    newApiKey.value = ''
    baseUrlsText.value = ''
    originalKeyMap.value.clear()
    apiKeyError.value = ''
    duplicateKeyIndex.value = -1
    targetModelOptions.value = []
    fetchingModels.value = false
    fetchModelsError.value = ''
    targetChannelModelOptions.value = {}
    targetChannelModelStatus.value = {}
    keyModelsStatus.value.clear()
    errors.name = ''
    errors.serviceType = ''
    errors.baseUrl = ''
    quickDraft.reset()
  }

  // loadChannelData：载入编辑目标 + 组件内 UI 状态同步（baseUrl 预览、模型缓存重置）。
  const loadChannelData = (channel: Channel) => {
    loadChannelDataDraft(channel)
    submitError.value = ''
    Object.assign(detailedSections, { connection: false, identity: false, compatibility: false, advanced: false })
    quickValuesBeforeReturn.value = null
    if (channel.baseUrls && channel.baseUrls.length > 0) {
      baseUrlsText.value = channel.baseUrls.join('\n')
    } else {
      baseUrlsText.value = channel.baseUrl || ''
    }
    originalKeyMap.value.clear()
    targetModelOptions.value = []
    fetchingModels.value = false
    fetchModelsError.value = ''
    targetChannelModelOptions.value = {}
    targetChannelModelStatus.value = {}
    keyModelsStatus.value.clear()
  }

  // 切到独立代理时填入真实默认地址，避免输入框只靠占位提示且校验立即报错。
  const handleProxyModeChange = (mode: string) => {
    if (mode === 'custom' && !form.proxyUrl.trim()) form.proxyUrl = DEFAULT_CUSTOM_PROXY_URL
  }

  watch(() => form.visionCapable, enabled => {
    if (enabled) {
      form.visionLayerEnabled = false
      form.visionLayerChannelId = ''
      form.visionLayerModel = ''
    } else if (!form.compaction.summaryCapable) {
      form.excludeFromConversation = false
    }
  })

  watch(() => form.excludeFromConversation, enabled => {
    if (enabled && !form.compaction.summaryCapable) {
      form.visionCapable = true
    }
  })

  watch(() => form.compaction.summaryCapable, enabled => {
    if (enabled) {
      form.excludeFromConversation = true
      form.compaction.summaryPool = false
    } else if (!form.visionCapable) {
      form.excludeFromConversation = false
    }
  })

  watch(() => [form.baseUrl, form.baseUrls.join('\n'), form.apiKeys.join('\n'), form.serviceType, form.useFullUrl,
    form.compaction.nativeSourceModel, form.compaction.nativeModel], () => {
    const original = props.channel
    if (!original || form.baseUrl !== original.baseUrl || form.baseUrls.join('\n') !== (original.baseUrls || []).join('\n') ||
      form.apiKeys.join('\n') !== original.apiKeys.join('\n') || form.serviceType !== original.serviceType ||
      form.useFullUrl !== !!original.useFullUrl || form.compaction.nativeSourceModel !== original.compaction?.nativeSourceModel ||
      form.compaction.nativeModel !== original.compaction?.nativeModel) {
      form.compaction.nativeCompatibilityConfirmed = false
    }
  })

  watch([() => form.poolId, visionChannelOptions, visionChannelsLoading], () => {
    if ((props.copySource || props.allowProtocolChange) && draftType !== props.channelType) return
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

  // 监听props变化
  watch(
    () => props.show,
    newShow => {
      if (!newShow) {
        providerDrawerOpen.value = false
        protocolDrafts.clear()
        draftType = null
      }
      if (newShow) {
        // 无论是编辑还是新增，都先清理密钥错误状态
        resetKeyFeedback()
        imagesExtraParamsError.value = ''
        imagesOutputError.value = ''
        protocolDrafts.clear()
        if (props.channel) {
          // 编辑模式：使用表单模式
          isQuickMode.value = false
          loadChannelData(props.channel)
        } else {
          loadProtocolDraft()
        }
        loadProtocolResources()
      }
    },
    { immediate: true }
  )

  watch(() => props.channelType, (_kind, previousKind) => {
    if (!props.show || props.channel || (!props.copySource && !props.allowProtocolChange) || draftType !== previousKind) return
    protocolDrafts.set(previousKind, {
      form: globalThis.structuredClone(toRaw(form)),
      baseUrlsText: baseUrlsText.value,
      quickInput: quickInput.value,
      quickChannelName: quickChannelName.value,
      quickMode: isQuickMode.value,
      presetEndpoint: quickPresetEndpoint.value,
      quickValues: quickValuesBeforeReturn.value
    })
    loadProtocolDraft()
    loadProtocolResources()
  })

  watch(
    () => props.channel,
    newChannel => {
      if (newChannel && props.show) {
        loadChannelData(newChannel)
      }
    }
  )

  // ESC键监听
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

  return {
    formRef,
    detailedSections,
    submitError,
    isQuickMode,
    draftPreset,
    providerDrawerOpen,
    applyProviderPreset,
    supportsClientIdentity,
    clientIdentityModeItems,
    clientIdentityHint,
    toggleMode,
    parseQuickInput,
    quickServiceType,
    isQuickFormValid,
    handleQuickSubmit,
    serviceTypeOptions,
    sourceModelOptions,
    targetModelPlaceholder,
    autoCompleteUrl,
    imagesExtraParamsError,
    imagesOutputError,
    isNativeSpecialOutput,
    addImagesExtraParam,
    removeImagesExtraParam,
    addApiKey,
    channelStatusOptions,
    proxyModeOptions,
    handleProxyModeChange,
    baseUrlsText,
    newApiKey,
    apiKeyError,
    copyNotice,
    duplicateKeyIndex,
    handleApiKeyInput,
    copiedKeyIndex,
    errors,
    rules,
    isEditing,
    isFormValid,
    visionChannelsLoading,
    poolsLoading,
    poolLoadError,
    poolOptions,
    visionChannelOptions,
    visionLayerChannelError,
    maskApiKey,
    removeApiKey,
    moveApiKeyToTop,
    moveApiKeyToBottom,
    copyApiKey,
    handleSubmit,
    handleCancel,
    quickInput,
    quickChannelName,
    detectedBaseUrls,
    detectedApiKeys,
    detectedChannelName,
    generatedChannelName,
    form,
    targetModelOptions,
    fetchingModels,
    fetchModelsError,
    targetChannelOptions,
    mappingTargetChannelsError,
    targetModelOptionsByChannel,
    targetStatusByChannel,
    keyModelsStatus,
    handleFetchModels,
    imagesProtocolLabel,
    detectedBaseUrl,
    channel: computed(() => props.channel),
    channelType: computed(() => props.channelType),
    saving: computed(() => props.saving)
  }
}
