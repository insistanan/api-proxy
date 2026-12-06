// 通用自定义上游参数的表单行与错误状态；编译规则见 channelExtraParams 工具。
import { ref } from 'vue'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'

export function useChannelExtraParamsForm(form: ChannelFormState) {
  const extraParamsError = ref('')

  const addExtraParam = () => {
    extraParamsError.value = ''
    form.extraParams.push({ key: '', value: '' })
  }

  const removeExtraParam = (index: number) => {
    extraParamsError.value = ''
    form.extraParams.splice(index, 1)
  }

  return { extraParamsError, addExtraParam, removeExtraParam }
}
