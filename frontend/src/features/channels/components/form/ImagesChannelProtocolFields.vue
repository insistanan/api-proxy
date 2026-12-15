<template>
  <div>
    <UiSelect
      v-model="form.serviceType"
      label="上游 API 协议"
      required
      :items="imagesProtocolOptions"
      :rules="[validateProtocol]"
      :error-messages="
        form.serviceType && !isImagesServiceType(form.serviceType) ? '该图片协议不受支持，请重新选择' : ''
      "
      prepend-inner-icon="mdi-cog"
    />
    <UiSelect
      v-if="form.serviceType === 'responses'"
      v-model="form.responsesModel"
      searchable
      creatable
      label="Responses 主模型（上游对话模型）"
      required
      placeholder="点击查询上游模型，也可手动输入"
      :items="targetModelOptions"
      item-title="title"
      item-value="value"
      :return-object="false"
      :loading="fetchingModels"
      :error-messages="fetchModelsError"
      :rules="[validateResponsesModel]"
      class="mt-4"
      @focus="handleFetchModels('')"
    />
  </div>
</template>

<script setup lang="ts">
import UiSelect from '@/shared/ui/select/Select.vue'
// 快速添加与详细编辑共用协议表单，避免默认值、必填校验和提示文案漂移。
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'
import { imagesProtocolOptions, isImagesServiceType } from '@/features/channels/utils/imagesChannelProtocol'

const { editor } = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const { form, targetModelOptions, fetchingModels, fetchModelsError, handleFetchModels } = editor

const validateProtocol = (value: unknown) =>
  (typeof value === 'string' && isImagesServiceType(value)) || '请选择 Images API 或 Responses API'

const validateResponsesModel = (value: unknown) =>
  (typeof value === 'string' && !!value.trim()) || '请填写支持图片生成工具的 Responses 主模型'
</script>
