// 渠道弹窗编排入口：连接独立草稿、快速输入和模型探测，管理校验、提交与关闭。
// 职责拆分在同目录的组合式函数中；本文件负责组装切片、协议草稿缓存与弹窗级联动。
import { ref, reactive, computed, watch, onUnmounted, toRaw } from 'vue'
import type { Channel } from '@/types'
import { imagesProtocolLabel, isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'
import { DEFAULT_CUSTOM_PROXY_URL, useChannelEditor } from '@/features/channels/composables/useChannelEditor'
import { applyVisionChannelPreset, type ChannelDraftPreset } from '@/features/channels/utils/channelDraftPreset'
import { isConversationProtocol, type ApiTab } from '@/features/channels/services/channel-api'
import { useChannelModels } from '@/features/channels/composables/useChannelModels'
import { useChannelModalOptions } from '@/features/channels/composables/useChannelModalOptions'
import {
  splitChannelBaseUrls,
  useChannelFormValidation
} from '@/features/channels/composables/useChannelFormValidation'
import { useChannelApiKeys } from '@/features/channels/composables/useChannelApiKeys'
import { useChannelExtraParamsForm } from '@/features/channels/composables/useChannelExtraParamsForm'
import { useChannelModalResources } from '@/features/channels/composables/useChannelModalResources'
import { useChannelQuickMode } from '@/features/channels/composables/useChannelQuickMode'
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

const closedSections = { connection: false, identity: false, compatibility: false, advanced: false }

function useVisionLayerRules(
  props: ChannelModalProps,
  form: ReturnType<typeof useChannelEditor>['form'],
  resources: ReturnType<typeof useChannelModalResources>,
  draftType: () => ApiTab | null
) {
  watch(
    () => form.visionCapable,
    enabled => {
      if (enabled) {
        form.visionLayerEnabled = false
        form.visionLayerChannelId = ''
        form.visionLayerModel = ''
      }
    }
  )
  watch([() => form.poolId, resources.visionChannelOptions, resources.visionChannelsLoading], () => {
    if ((props.copySource || props.allowProtocolChange) && draftType() !== props.channelType) return
    if (resources.visionChannelsLoading.value || resources.visionChannelsError.value) return
    if (
      form.visionLayerChannelId &&
      !resources.visionChannelOptions.value.some(option => option.value === form.visionLayerChannelId)
    ) {
      form.visionLayerChannelId = ''
    }
  })
  watch(
    () => form.visionLayerEnabled,
    enabled => {
      if (enabled) form.visionCapable = false
      else {
        form.visionLayerChannelId = ''
        form.visionLayerModel = ''
      }
    }
  )
}

function loadProtocolResources(
  type: ApiTab,
  resources: ReturnType<typeof useChannelModalResources>,
  models: ReturnType<typeof useChannelModels>
) {
  resources.resetResourceState()
  if (isConversationProtocol(type)) void resources.loadVisionChannels()
  void resources.loadPools()
  void models.loadMappingTargetChannels()
}

interface ChannelDraftContext {
  props: ChannelModalProps
  form: ReturnType<typeof useChannelEditor>['form']
  detailedSections: typeof closedSections
  baseUrlsText: ReturnType<typeof ref<string>>
  options: ReturnType<typeof useChannelModalOptions>
  quick: ReturnType<typeof useChannelQuickMode>
  loadChannelCopy: ReturnType<typeof useChannelEditor>['loadChannelCopy']
  resetForm: () => void
}

function createChannelDraftCache(ctx: ChannelDraftContext) {
  const { props, form, detailedSections, baseUrlsText, options, quick, loadChannelCopy, resetForm } = ctx
  const capture = () => ({
    form: globalThis.structuredClone(toRaw(form)),
    urls: baseUrlsText.value ?? '',
    input: quick.quickInput.value,
    name: quick.quickChannelName.value,
    mode: quick.isQuickMode.value,
    endpoint: quick.quickPresetEndpoint.value,
    previous: quick.quickValuesBeforeReturn.value
  })
  const drafts = new Map<ApiTab, ReturnType<typeof capture>>()
  let draftType: ApiTab | null = null

  const loadDraft = () => {
    resetForm()
    const cached = drafts.get(props.channelType)
    if (cached) {
      Object.assign(form, cached.form)
      baseUrlsText.value = cached.urls
      quick.quickInput.value = cached.input
      quick.quickChannelName.value = cached.name
      quick.quickPresetEndpoint.value = cached.endpoint
      quick.quickValuesBeforeReturn.value = cached.previous
      quick.isQuickMode.value = cached.mode
      quick.parseQuickInput()
      form.serviceType = cached.form.serviceType
    } else if (props.copySource) {
      loadChannelCopy(props.copySource, props.copySourceType ?? props.channelType)
      const supported =
        props.channelType === 'images'
          ? isImagesServiceType(form.serviceType)
          : options.serviceTypeOptions.value.some(option => option.value === form.serviceType)
      if (!supported) form.serviceType = ''
      baseUrlsText.value = form.baseUrls.length ? form.baseUrls.join('\n') : form.baseUrl
      quick.isQuickMode.value = false
    } else {
      quick.isQuickMode.value = true
      if (props.draftPreset) {
        applyVisionChannelPreset(form)
        if (!form.serviceType) form.serviceType = quick.getDefaultServiceTypeValue()
        detailedSections.compatibility = true
      }
    }
    draftType = props.channelType
  }

  return {
    getType: () => draftType,
    clear: () => drafts.clear(),
    resetType: () => {
      draftType = null
    },
    save: (kind: ApiTab) => {
      drafts.set(kind, capture())
    },
    loadDraft
  }
}

function bindChannelModalWatchers(ctx: {
  props: ChannelModalProps
  keys: ReturnType<typeof useChannelApiKeys>
  extras: ReturnType<typeof useChannelExtraParamsForm>
  quick: ReturnType<typeof useChannelQuickMode>
  resources: ReturnType<typeof useChannelModalResources>
  models: ReturnType<typeof useChannelModels>
  draftCache: ReturnType<typeof createChannelDraftCache>
  loadExisting: (channel: Channel) => void
}) {
  const { props, keys, extras, quick, resources, models, draftCache, loadExisting } = ctx
  watch(
    () => props.show,
    show => {
      draftCache.clear()
      if (!show) {
        quick.providerDrawerOpen.value = false
        draftCache.resetType()
        return
      }
      keys.resetKeyFeedback()
      extras.imagesExtraParamsError.value = ''
      extras.imagesOutputError.value = ''
      extras.extraParamsError.value = ''
      if (props.channel) {
        quick.isQuickMode.value = false
        loadExisting(props.channel)
      } else {
        draftCache.loadDraft()
      }
      loadProtocolResources(props.channelType, resources, models)
    },
    { immediate: true }
  )
  watch(
    () => props.channelType,
    (_kind, previousKind) => {
      if (
        !props.show ||
        props.channel ||
        (!props.copySource && !props.allowProtocolChange) ||
        draftCache.getType() !== previousKind
      )
        return
      draftCache.save(previousKind)
      draftCache.loadDraft()
      loadProtocolResources(props.channelType, resources, models)
    }
  )
  watch(
    () => props.channel,
    channel => {
      if (channel && props.show) loadExisting(channel)
    }
  )
}

export function useChannelModal(props: ChannelModalProps, emit: ChannelModalEmit) {
  const formRef = ref()
  const detailedSections = reactive({ ...closedSections })
  const submitError = ref('')
  const draftPreset = computed(() => props.draftPreset ?? null)
  const isEditing = computed(() => !!props.channel)
  const {
    form,
    resetForm: resetDraft,
    loadChannelData,
    loadChannelCopy,
    buildPayload
  } = useChannelEditor(() => props.channelType)
  const baseUrlsText = ref('')

  watch(baseUrlsText, text => {
    const urls = splitChannelBaseUrls(text)
    form.baseUrl = urls[0] ?? ''
    form.baseUrls = urls.length > 1 ? urls : []
  })

  const options = useChannelModalOptions(props)
  const resources = useChannelModalResources({ props, form, protocolLabel: options.protocolLabel })
  const { poolsLoading, poolLoadError } = resources
  const { rules, isFormValid, isImagesProtocolValid } = useChannelFormValidation({
    props,
    form,
    poolsLoading,
    poolLoadError
  })
  const keys = useChannelApiKeys(form)
  const extras = useChannelExtraParamsForm(form)
  const { handleSubmit, saveQuickDraft } = useChannelModalSubmit({
    props,
    formRef,
    form,
    emit,
    isEditing,
    isFormValid,
    apiKeyError: keys.apiKeyError,
    submitError,
    detailedSections,
    imagesOutputError: extras.imagesOutputError,
    imagesExtraParamsError: extras.imagesExtraParamsError,
    extraParamsError: extras.extraParamsError,
    buildPayload
  })
  const quick = useChannelQuickMode({
    props,
    form,
    saveQuickDraft,
    isEditing,
    serviceTypeOptions: options.serviceTypeOptions,
    isImagesProtocolValid,
    poolsLoading,
    poolLoadError,
    baseUrlsText,
    submitError
  })
  const models = useChannelModels(props, form, quick.isQuickMode, quick.quickDraft)

  const resetFormFeedback = () => {
    submitError.value = ''
    Object.assign(detailedSections, closedSections)
    quick.quickValuesBeforeReturn.value = null
    models.clearModelCandidates()
  }

  const resetForm = () => {
    resetDraft()
    form.poolId = props.initialPoolId ?? 'default'
    resetFormFeedback()
    quick.providerDrawerOpen.value = false
    quick.quickPresetEndpoint.value = undefined
    keys.newApiKey.value = ''
    baseUrlsText.value = ''
    keys.apiKeyError.value = ''
    keys.duplicateKeyIndex.value = -1
    quick.quickDraft.reset()
  }

  const loadExisting = (channel: Channel) => {
    loadChannelData(channel)
    resetFormFeedback()
    baseUrlsText.value = channel.baseUrls?.length ? channel.baseUrls.join('\n') : channel.baseUrl || ''
  }

  const draftCache = createChannelDraftCache({
    props,
    form,
    detailedSections,
    baseUrlsText,
    options,
    quick,
    loadChannelCopy,
    resetForm
  })

  useVisionLayerRules(props, form, resources, draftCache.getType)
  bindChannelModalWatchers({ props, keys, extras, quick, resources, models, draftCache, loadExisting })

  const handleCancel = () => {
    if (props.saving) return
    emit('update:show', false)
    resetForm()
  }
  onUnmounted(keys.clearCopyTimer)

  const handleProxyModeChange = (mode: string) => {
    if (mode === 'custom' && !form.proxyUrl.trim()) form.proxyUrl = DEFAULT_CUSTOM_PROXY_URL
  }

  return {
    ...options,
    ...resources,
    ...keys,
    ...extras,
    ...quick,
    ...models,
    formRef,
    form,
    detailedSections,
    submitError,
    draftPreset,
    rules,
    isEditing,
    baseUrlsText,
    handleSubmit,
    handleCancel,
    handleProxyModeChange,
    imagesProtocolLabel,
    channel: computed(() => props.channel),
    channelType: computed(() => props.channelType),
    saving: computed(() => props.saving)
  }
}
