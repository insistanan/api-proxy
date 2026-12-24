// 渠道弹窗编排入口：连接独立草稿、快速输入、模型探测与统一草稿快照，管理校验、提交与关闭。
import { ref, reactive, computed, watch, onUnmounted } from 'vue'
import type { ApiTab } from '@/types/channel'
import { imagesProtocolLabel } from '@/features/channels/utils/imagesChannelProtocol'
import { DEFAULT_CUSTOM_PROXY_URL, useChannelEditor } from '@/features/channels/composables/useChannelEditor'
import { isConversationProtocol } from '@/features/channels/services/channel-api'
import { useChannelModels } from '@/features/channels/composables/useChannelModels'
import { useChannelModalOptions } from '@/features/channels/composables/useChannelModalOptions'
import { useChannelFormValidation } from '@/features/channels/composables/useChannelFormValidation'
import { useChannelApiKeys } from '@/features/channels/composables/useChannelApiKeys'
import { useChannelExtraParamsForm } from '@/features/channels/composables/useChannelExtraParamsForm'
import { useChannelModalResources } from '@/features/channels/composables/useChannelModalResources'
import { useChannelQuickMode } from '@/features/channels/composables/useChannelQuickMode'
import { useChannelModalSubmit } from '@/features/channels/composables/useChannelModalSubmit'
import { useChannelModalDrafts } from '@/features/channels/composables/useChannelModalDrafts'
import {
  DEFAULT_CLOSED_SECTIONS,
  type ChannelModalEmit,
  type ChannelModalProps
} from '@/features/channels/composables/channelModalTypes'

export type { ChannelModalEmit, ChannelModalProps }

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

function bindChannelModalWatchers(ctx: {
  props: ChannelModalProps
  keys: ReturnType<typeof useChannelApiKeys>
  extras: ReturnType<typeof useChannelExtraParamsForm>
  quick: ReturnType<typeof useChannelQuickMode>
  resources: ReturnType<typeof useChannelModalResources>
  models: ReturnType<typeof useChannelModels>
  drafts: ReturnType<typeof useChannelModalDrafts>
}) {
  const { props, keys, extras, quick, resources, models, drafts } = ctx
  watch(
    () => props.show,
    show => {
      if (!show) {
        quick.providerDrawerOpen.value = false
        drafts.resetOnClose()
        return
      }
      keys.resetKeyFeedback()
      extras.imagesExtraParamsError.value = ''
      extras.imagesOutputError.value = ''
      extras.extraParamsError.value = ''
      if (props.channel) {
        drafts.loadExisting(props.channel)
      } else {
        drafts.openNewOrCopy()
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
        drafts.getType() !== previousKind
      )
        return
      drafts.switchProtocol(previousKind)
      loadProtocolResources(props.channelType, resources, models)
    }
  )
  watch(
    () => props.channel,
    channel => {
      if (channel && props.show) drafts.loadExisting(channel)
    }
  )
}

export function useChannelModal(props: ChannelModalProps, emit: ChannelModalEmit) {
  const formRef = ref()
  const detailedSections = reactive({ ...DEFAULT_CLOSED_SECTIONS })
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
    Object.assign(detailedSections, DEFAULT_CLOSED_SECTIONS)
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

  const drafts = useChannelModalDrafts({
    props,
    form,
    detailedSections,
    baseUrlsText,
    newApiKey: keys.newApiKey,
    options,
    quick,
    loadChannelData,
    loadChannelCopy,
    resetForm,
    resetFormFeedback
  })

  useVisionLayerRules(props, form, resources, drafts.getType)
  bindChannelModalWatchers({ props, keys, extras, quick, resources, models, drafts })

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
    dirty: drafts.dirty,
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
