// 图片协议表单的扩展参数行与输出校验错误状态；校验本身复用 imagesChannelProtocol 工具。
import { computed, ref, watch } from 'vue'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'

export function useChannelImagesForm(form: ChannelFormState) {
  const imagesExtraParamsError = ref('')
  const imagesOutputError = ref('')
  const isNativeSpecialOutput = computed(() => form.serviceType === 'openai' && (
    form.imagesOutputFormat === 'gif' || form.imagesOutputFormat === 'svg'
  ))
  watch(() => [form.imagesOutputFormat, form.imagesFrameCount, form.imagesFrameDurationMs, form.serviceType], () => {
    imagesOutputError.value = ''
  })

  const addImagesExtraParam = () => {
    imagesExtraParamsError.value = ''
    form.imagesExtraParams.push({ key: '', value: '' })
  }

  const removeImagesExtraParam = (index: number) => {
    imagesExtraParamsError.value = ''
    form.imagesExtraParams.splice(index, 1)
  }

  return {
    imagesExtraParamsError,
    imagesOutputError,
    isNativeSpecialOutput,
    addImagesExtraParam,
    removeImagesExtraParam
  }
}
