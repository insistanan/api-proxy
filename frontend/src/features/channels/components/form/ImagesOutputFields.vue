<template>
  <div>
    <UiSelect
      v-model="form.imagesOutputFormat"
      :items="imagesOutputFormatOptions"
      label="输出格式"
    />
    <div v-if="form.imagesOutputFormat === 'gif'" class="grid grid-cols-12 gap-4 mt-1">
      <UiInput
v-model="form.imagesFrameCount"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="GIF 帧数"
        type="number"
        min="2"
        max="16"
        step="1"
        :rules="[validateImagesFrameCount]"
        density="comfortable"
      />
      <UiInput
v-model="form.imagesFrameDurationMs"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="每帧时长（毫秒）"
        type="number"
        min="20"
        :max="form.serviceType === 'responses' ? 2000 : undefined"
        step="1"
        :rules="[value => validateImagesFrameDuration(value, form.serviceType)]"
        density="comfortable"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
// 快速添加和详细编辑共用输出表单，格式与 GIF 参数都写入独立渠道设置。
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'
import { imagesOutputFormatOptions, validateImagesFrameCount, validateImagesFrameDuration } from '@/features/channels/utils/imagesChannelProtocol'

const { editor } = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const { form } = editor
</script>
