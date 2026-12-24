// 渠道弹窗草稿缓存与脏状态基线：统一管理多协议草稿往返、Base URL 同步与 useDraftSnapshot。
import { ref, toRaw, watch, type ComputedRef, type Ref } from 'vue'
import type { Channel } from '@/types'
import type { ApiTab } from '@/types/channel'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'
import { applyVisionChannelPreset } from '@/features/channels/utils/channelDraftPreset'
import type { ChannelPresetEndpoint } from '@/features/channels/utils/channelPresets'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { splitChannelBaseUrls } from '@/features/channels/composables/useChannelFormValidation'
import type { QuickTransferValues } from '@/features/channels/composables/useChannelQuickMode'
import type { ChannelDetailedSections, ChannelModalProps } from '@/features/channels/composables/channelModalTypes'

export interface ChannelModalDraftOptions {
  serviceTypeOptions: ComputedRef<Array<{ title: string; value: string }>>
}

export interface ChannelModalDraftQuickState {
  isQuickMode: Ref<boolean>
  quickInput: Ref<string>
  quickChannelName: Ref<string>
  quickPresetEndpoint: Ref<ChannelPresetEndpoint | undefined>
  quickValuesBeforeReturn: Ref<QuickTransferValues | null>
  parseQuickInput: (value?: string) => void
  getDefaultServiceTypeValue: () => Channel['serviceType']
}

export interface UseChannelModalDraftsDeps {
  props: ChannelModalProps
  form: ChannelFormState
  detailedSections: ChannelDetailedSections
  baseUrlsText: Ref<string>
  newApiKey: Ref<string>
  options: ChannelModalDraftOptions
  quick: ChannelModalDraftQuickState
  loadChannelData: (channel: Channel) => void
  loadChannelCopy: (channel: Channel, sourceType: ApiTab) => void
  resetForm: () => void
  resetFormFeedback: () => void
}

export function useChannelModalDrafts(deps: UseChannelModalDraftsDeps) {
  const {
    props,
    form,
    detailedSections,
    baseUrlsText,
    newApiKey,
    options,
    quick,
    loadChannelData,
    loadChannelCopy,
    resetForm,
    resetFormFeedback
  } = deps

  const syncBaseUrls = (text: string) => {
    const urls = splitChannelBaseUrls(text)
    form.baseUrl = urls[0] ?? ''
    form.baseUrls = urls.length > 1 ? urls : []
  }

  // 同步回写，保证载入渠道或恢复草稿后立即可安全拍摄干净基线。
  watch(baseUrlsText, syncBaseUrls, { flush: 'sync' })

  const readComparableCurrent = () => ({
    form,
    baseUrlsText: baseUrlsText.value,
    newApiKey: newApiKey.value,
    quickInput: quick.quickInput.value,
    quickChannelName: quick.quickChannelName.value
  })

  const captureDraft = () => {
    const clonedForm = globalThis.structuredClone(toRaw(form))
    const urls = baseUrlsText.value
    const pendingKey = newApiKey.value
    const input = quick.quickInput.value
    const name = quick.quickChannelName.value
    return {
      form: clonedForm,
      urls,
      pendingKey,
      input,
      name,
      mode: quick.isQuickMode.value,
      endpoint: quick.quickPresetEndpoint.value,
      previous: quick.quickValuesBeforeReturn.value,
      comparable: JSON.stringify({
        form: clonedForm,
        baseUrlsText: urls,
        newApiKey: pendingKey,
        quickInput: input,
        quickChannelName: name
      })
    }
  }

  type CachedDraft = ReturnType<typeof captureDraft>
  const drafts = new Map<ApiTab, CachedDraft>()
  const protocolBaselines = new Map<ApiTab, string>()
  const draftVersion = ref(0)
  let draftType: ApiTab | null = null

  const serializeCurrent = () => JSON.stringify(readComparableCurrent())

  const { dirty, markSaved } = useDraftSnapshot(() => {
    void draftVersion.value
    const modifiedOtherProtocols = Array.from(drafts.entries())
      .filter(([kind, entry]) => kind !== props.channelType && entry.comparable !== protocolBaselines.get(kind))
      .sort(([left], [right]) => left.localeCompare(right))
      .map(([kind, entry]) => [kind, entry.comparable])
    return [props.channelType, readComparableCurrent(), modifiedOtherProtocols]
  })

  const clear = () => {
    drafts.clear()
    protocolBaselines.clear()
    draftVersion.value++
  }

  const applyDraftForCurrentProtocol = () => {
    resetForm()
    const cached = drafts.get(props.channelType)
    if (cached) {
      Object.assign(form, globalThis.structuredClone(cached.form))
      baseUrlsText.value = cached.urls
      newApiKey.value = cached.pendingKey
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
      const urls = form.baseUrls.length ? form.baseUrls.join('\n') : form.baseUrl
      baseUrlsText.value = urls
      syncBaseUrls(urls)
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
    if (!protocolBaselines.has(props.channelType)) {
      protocolBaselines.set(props.channelType, serializeCurrent())
    }
  }

  const openNewOrCopy = () => {
    clear()
    applyDraftForCurrentProtocol()
    markSaved()
  }

  const loadExisting = (channel: Channel) => {
    clear()
    quick.isQuickMode.value = false
    loadChannelData(channel)
    resetFormFeedback()
    newApiKey.value = ''
    const urls = channel.baseUrls?.length ? channel.baseUrls.join('\n') : channel.baseUrl || ''
    baseUrlsText.value = urls
    syncBaseUrls(urls)
    draftType = props.channelType
    protocolBaselines.set(props.channelType, serializeCurrent())
    markSaved()
  }

  const switchProtocol = (previousKind: ApiTab) => {
    drafts.set(previousKind, captureDraft())
    applyDraftForCurrentProtocol()
    draftVersion.value++
  }

  const resetOnClose = () => {
    clear()
    draftType = null
  }

  return {
    dirty,
    getType: () => draftType,
    openNewOrCopy,
    loadExisting,
    switchProtocol,
    resetOnClose
  }
}
