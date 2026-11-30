<template>
  <div>
    <UiSelect
      :model-value="serviceType"
      label="上游 API 协议 *"
      :items="imagesProtocolOptions"
      :rules="[validateProtocol]"
      :error-messages="serviceType && !isImagesServiceType(serviceType) ? '该图片协议不受支持，请重新选择' : ''"
      prepend-inner-icon="mdi-cog"
      variant="outlined"
      density="comfortable"
      @update:model-value="$emit('update:serviceType', $event)"
    />
    <UiSelect
      v-if="serviceType === 'responses'"
      searchable
      creatable
      :model-value="responsesModel"
      label="Responses 主模型（上游对话模型）*"
      placeholder="点击查询上游模型，也可手动输入"
      :items="modelOptions"
      item-title="title"
      item-value="value"
      :return-object="false"
      :loading="modelsLoading"
      :error-messages="modelsError"
      :rules="[validateResponsesModel]"
      variant="outlined"
      density="comfortable"
      class="mt-4"
      @focus="$emit('fetch-models')"
      @update:model-value="$emit('update:responsesModel', $event)"
    />
  </div>
</template>

<script setup lang="ts">
import UiSelect from '@/shared/ui/select/Select.vue'
// 快速添加与详细编辑共用协议表单，避免默认值、必填校验和提示文案漂移。
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { imagesProtocolOptions, isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'

defineProps<{
  serviceType: ChannelFormState['serviceType']
  responsesModel: string
  modelOptions: Array<{ title: string; value: string }>
  modelsLoading: boolean
  modelsError: string
}>()
defineEmits<{
  'update:serviceType': [value: ChannelFormState['serviceType']]
  'update:responsesModel': [value: string]
  'fetch-models': []
}>()

const validateProtocol = (value: unknown) => (
  typeof value === 'string' && isImagesServiceType(value)
) || '请选择 Images API 或 Responses API'

const validateResponsesModel = (value: unknown) => (
  typeof value === 'string' && !!value.trim()
) || '请填写支持图片生成工具的 Responses 主模型'
</script>
