// 详细表单提交：字段校验展开定位、图片参数编译与保存事件发送。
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
  buildPayload: (isEditing: boolean, imagesExtraParams?: Record<string, string>, extraParams?: Record<string, string>) => Omit<Channel, 'id' | 'index' | 'latency'>
}

export function useChannelModalSubmit(deps: UseChannelModalSubmitDeps) {
  const { props, formRef, form, emit, isEditing, isFormValid, apiKeyError, submitError, detailedSections, imagesOutputError, imagesExtraParamsError, extraParamsError, buildPayload } = deps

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
    const target = invalidField?.querySelector<HTMLElement>('input:not(:disabled), textarea:not(:disabled), button:not(:disabled)')
      ?? invalidField
    target?.focus({ preventScroll: true })
    target?.scrollIntoView({ block: 'center', behavior: 'instant' })
  }

  const getCacheKeepaliveError = () => {
    if (!supportsCacheKeepalive(props.channelType, form.serviceType)) return ''
    const error = validateCacheKeepalive(form.cacheKeepalive)
    if (error) return error
    return form.cacheKeepalive.enabled && form.lowQuality ? '缓存保活需要真实上游用量，请先关闭低质量渠道标记' : ''
  }

  const prepareImagesParams = () => {
    imagesOutputError.value = validateImagesOutputSettings(form)
    if (imagesOutputError.value) return { error: imagesOutputError.value, params: undefined }

    const compiled = compileImagesExtraParams(form.imagesExtraParams)
    imagesExtraParamsError.value = compiled.error
    return compiled
  }

  const prepareExtraParams = () => {
    const compiled = compileChannelExtraParams(form.extraParams)
    extraParamsError.value = compiled.error
    return compiled
  }

  const handleSubmit = async () => {
    const formInstance = formRef.value
    if (props.saving || !formInstance) return

    submitError.value = getCacheKeepaliveError()
    if (submitError.value) return
    if (!form.apiKeys.length) apiKeyError.value = '请至少添加一个 API 密钥'
    const { valid } = await formInstance.validate()
    if (!valid || !isFormValid.value) {
      return revealFormError('尚有配置未完成，请检查标出的字段；折叠区域中的错误会自动展开。')
    }

    const images = props.channelType === 'images' ? prepareImagesParams() : undefined
    if (images?.error) return revealFormError(images.error)

    const extra = isConversationProtocol(props.channelType) ? prepareExtraParams() : undefined
    if (extra?.error) return revealFormError(extra.error)

    try {
      emit('save', buildPayload(isEditing.value, images?.params, extra?.params))
    } catch (error) {
      submitError.value = error instanceof Error ? error.message : '渠道配置无法保存，请检查参数'
    }
  }

  return { handleSubmit }
}
