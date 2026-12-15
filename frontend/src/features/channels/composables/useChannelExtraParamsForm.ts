import { computed, ref, watch } from 'vue'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'

function useParameterRows(form: ChannelFormState, field: 'extraParams' | 'imagesExtraParams') {
  const error = ref('')
  const add = () => {
    error.value = ''
    form[field].push({ key: '', value: '' })
  }
  const remove = (index: number) => {
    error.value = ''
    form[field].splice(index, 1)
  }
  return { error, add, remove }
}

export function useChannelExtraParamsForm(form: ChannelFormState) {
  const extra = useParameterRows(form, 'extraParams')
  const images = useParameterRows(form, 'imagesExtraParams')
  const imagesOutputError = ref('')
  const isNativeSpecialOutput = computed(
    () => form.serviceType === 'openai' && (form.imagesOutputFormat === 'gif' || form.imagesOutputFormat === 'svg')
  )
  watch(
    () => [form.imagesOutputFormat, form.imagesFrameCount, form.imagesFrameDurationMs, form.serviceType],
    () => {
      imagesOutputError.value = ''
    }
  )
  return {
    extraParamsError: extra.error,
    addExtraParam: extra.add,
    removeExtraParam: extra.remove,
    imagesExtraParamsError: images.error,
    addImagesExtraParam: images.add,
    removeImagesExtraParam: images.remove,
    imagesOutputError,
    isNativeSpecialOutput
  }
}
