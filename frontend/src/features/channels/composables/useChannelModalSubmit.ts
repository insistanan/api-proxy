// 提交共用参数编译与载荷构造；详细表单额外展开并定位错误。
import { nextTick, type ComputedRef, type Ref } from 'vue'
import type { Channel } from '@/types'
import { validateImagesOutputSettings } from '@/features/channels/utils/imagesChannelProtocol'
import { compileImagesExtraParams } from '@/features/channels/utils/imagesExtraParams'
import { compileChannelExtraParams } from '@/features/channels/utils/channelExtraParams'
import { isConversationProtocol } from '@/features/channels/services/channel-api'
import { supportsCacheKeepalive, validateCacheKeepalive } from '@/features/channels/utils/cacheKeepalive'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import type { ChannelModalProps, ChannelModalEmit } from '@/features/channels/composables/useChannelModal'

/** 表单组件实例：UiForm 暴露的校验方法与根元素。 */
interface ChannelFormInstance {
  $el?: HTMLElement
  validate: () => Promise<{ valid: boolean }>
}

interface UseChannelModalSubmitDeps {
  props: ChannelModalProps
  formRef: Ref<ChannelFormInstance | null | undefined>
  form: ChannelFormState
  emit: ChannelModalEmit
  isEditing: ComputedRef<boolean>
  isFormValid: ComputedRef<boolean>
  apiKeyError: Ref<string>
  submitError: Ref<string>
  detailedSections: { connection: boolean; identity: boolean; compatibility: boolean; advanced: boolean }
  imagesOutputError: Ref<string>
  imagesExtraParamsError: Ref<string>
  extraParamsError: Ref<string>
  buildPayload: (
    isEditing: boolean,
    imagesExtraParams?: Record<string, string>,
    extraParams?: Record<string, string>
  ) => Omit<Channel, 'id' | 'index' | 'latency'>
}

export function useChannelModalSubmit(deps: UseChannelModalSubmitDeps) {
  const {
    props,
    formRef,
    form,
    emit,
    isEditing,
    isFormValid,
    apiKeyError,
    submitError,
    detailedSections,
    imagesOutputError,
    imagesExtraParamsError,
    extraParamsError,
    buildPayload
  } = deps

  // 字段校验和自定义参数校验共用展开和定位流程。
  const revealFormError = async (message: string) => {
    submitError.value = message
    await nextTick()
    const formElement = formRef.value?.$el
    if (!formElement) return
    const errorSelector = '[aria-invalid="true"], [data-form-error="true"]'
    for (const section of ['connection', 'identity', 'compatibility', 'advanced'] as const) {
      if (formElement.querySelector(`[data-form-section="${section}"]`)?.querySelector(errorSelector)) {
        detailedSections[section] = true
      }
    }
    await nextTick()
    const invalidField = formElement.querySelector<HTMLElement>(errorSelector)
    const target =
      invalidField?.querySelector<HTMLElement>(
        'input:not(:disabled), textarea:not(:disabled), button:not(:disabled)'
      ) ??
      invalidField ??
      formElement.querySelector<HTMLElement>('[data-submit-error]')
    target?.focus({ preventScroll: true })
    target?.scrollIntoView({ block: 'center', behavior: 'instant' })
  }

  const getCacheKeepaliveError = () => {
    if (!supportsCacheKeepalive(props.channelType, form.serviceType)) return ''
    const error = validateCacheKeepalive(form.cacheKeepalive)
    if (error) return error
    return form.cacheKeepalive.enabled && form.lowQuality ? '缓存保活需要真实上游用量，请先关闭低质量渠道标记' : ''
  }

  const saveDraft = (quick = false) => {
    const showError = (message: string) => {
      if (!quick) return revealFormError(message)
      submitError.value = message
    }
    const images = props.channelType === 'images' ? compileImagesExtraParams(form.imagesExtraParams) : undefined
    const extra = isConversationProtocol(props.channelType) ? compileChannelExtraParams(form.extraParams) : undefined
    if (!quick) {
      if (images) imagesExtraParamsError.value = images.error
      if (extra) extraParamsError.value = extra.error
    }
    const error = images?.error || extra?.error
    if (error) return showError(error)
    try {
      const payload = buildPayload(!quick && isEditing.value, images?.params, extra?.params)
      if (quick) {
        emit('save', payload, { isQuickAdd: props.draftPreset !== 'vision' })
        submitError.value = ''
      } else {
        emit('save', payload)
      }
    } catch (error) {
      const message = error instanceof Error ? error.message : '渠道配置无法保存，请检查参数'
      return showError(message)
    }
  }

  const handleSubmit = async () => {
    const formInstance = formRef.value
    if (props.saving || !formInstance) return

    submitError.value = getCacheKeepaliveError()
    if (submitError.value) {
      detailedSections.connection = true
      return revealFormError(submitError.value)
    }
    if (!form.apiKeys.length) apiKeyError.value = '请至少添加一个 API 密钥'
    const { valid } = await formInstance.validate()
    if (!valid || !isFormValid.value) {
      return revealFormError('尚有配置未完成，请检查标出的字段；折叠区域中的错误会自动展开。')
    }

    if (props.channelType === 'images') {
      imagesOutputError.value = validateImagesOutputSettings(form)
      if (imagesOutputError.value) return revealFormError(imagesOutputError.value)
    }
    return saveDraft()
  }

  return {
    handleSubmit,
    saveQuickDraft: () => {
      void saveDraft(true)
    }
  }
}
