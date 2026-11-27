// 详细表单提交：字段校验展开定位、图片参数编译与保存事件发送。
import { nextTick, type ComputedRef, type Ref } from 'vue'
import type { Channel } from '@/api'
import { validateImagesOutputSettings } from '@/features/channels/utils/imagesChannelProtocol'
import { compileImagesExtraParams } from '@/features/channels/utils/imagesExtraParams'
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
  isFormValid: ComputedRef<boolean | ''>
  apiKeyError: Ref<string>
  submitError: Ref<string>
  detailedSections: { connection: boolean; identity: boolean; compatibility: boolean; advanced: boolean }
  imagesOutputError: Ref<string>
  imagesExtraParamsError: Ref<string>
  buildPayload: (isEditing: boolean, imagesExtraParams?: Record<string, string>) => Omit<Channel, 'id' | 'index' | 'latency'>
}

export function useChannelModalSubmit(deps: UseChannelModalSubmitDeps) {
  const { props, formRef, form, emit, isEditing, isFormValid, apiKeyError, submitError, detailedSections, imagesOutputError, imagesExtraParamsError, buildPayload } = deps

  // 字段校验和自定义参数校验共用展开和定位流程。
  const revealFormError = async () => {
    await nextTick()
    const formElement = formRef.value?.$el as HTMLElement | undefined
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

  const handleSubmit = async () => {
    if (props.saving || !formRef.value) return

    submitError.value = ''
    if (supportsCacheKeepalive(props.channelType, form.serviceType)) {
      submitError.value = validateCacheKeepalive(form.cacheKeepalive)
      if (!submitError.value && form.cacheKeepalive.enabled && form.lowQuality) {
        submitError.value = '缓存保活需要真实上游用量，请先关闭低质量渠道标记'
      }
      if (submitError.value) return
    }
    if (!form.apiKeys.length) apiKeyError.value = '请至少添加一个 API 密钥'
    const { valid } = await formRef.value.validate()
    if (!valid || !isFormValid.value) {
      submitError.value = '尚有配置未完成，请检查标出的字段；折叠区域中的错误会自动展开。'
      await revealFormError()
      return
    }

    let imagesExtraParams: Record<string, string> | undefined
    if (props.channelType === 'images') {
      imagesOutputError.value = validateImagesOutputSettings(form)
      if (imagesOutputError.value) {
        submitError.value = imagesOutputError.value
        await revealFormError()
        return
      }
      const compiled = compileImagesExtraParams(form.imagesExtraParams)
      if (compiled.error) {
        imagesExtraParamsError.value = compiled.error
        submitError.value = compiled.error
        await revealFormError()
        return
      }
      imagesExtraParamsError.value = ''
      imagesExtraParams = compiled.params
    }

    try {
      emit('save', buildPayload(isEditing.value, imagesExtraParams))
    } catch (error) {
      submitError.value = error instanceof Error ? error.message : '渠道配置无法保存，请检查参数'
    }
  }

  return { handleSubmit }
}
