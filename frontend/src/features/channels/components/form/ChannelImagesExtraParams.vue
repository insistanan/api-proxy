<template>
  <div class="min-w-0 col-span-12">
    <UiCard variant="outlined" rounded="lg">
      <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center justify-between p-4 pb-2">
        <div class="flex items-center gap-2">
          <UiIcon color="primary">mdi-code-json</UiIcon>
          <span class="text-base font-bold">自定义请求参数（仅 Images API）</span>
        </div>
        <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="addImagesExtraParam">
          添加
        </UiButton>
      </div>
      <div class="p-4 pt-2">
        <p class="text-sm text-muted-foreground mb-3">{{ form.serviceType === 'responses' ? '当前使用 Responses API：这些参数只会保存，不会写入上游请求；图片模型由上方模型重定向设置。' : '同名参数覆盖客户端传入的值；model、stream 由上方专用设置控制。值支持 JSON 类型，纯文本按字符串发送。' }}</p>
        <div v-if="form.imagesExtraParams.length" class="flex flex-col gap-3">
          <div
            v-for="(row, index) in form.imagesExtraParams"
            :key="index"
            class="flex items-center gap-2"
          >
            <UiInput
              v-model="row.key"
              label="参数名"
              placeholder="例如：watermark"
              variant="outlined"
              density="comfortable"
              hide-details
              class="flex-1-1"
              @update:model-value="imagesExtraParamsError = ''"
            />
            <UiInput
              v-model="row.value"
              label="参数值"
              placeholder="例如：false 或 &quot;false&quot;"
              variant="outlined"
              density="comfortable"
              hide-details
              class="flex-1-1"
              @update:model-value="imagesExtraParamsError = ''"
            />
            <UiButton
              size="small"
              color="error"
              icon
              variant="text"
              title="删除参数"
              @click="removeImagesExtraParam(index)"
            >
              <UiIcon size="small" color="error">mdi-delete</UiIcon>
            </UiButton>
          </div>
        </div>
        <div v-if="imagesExtraParamsError" class="text-destructive text-xs mt-2" data-form-error="true" tabindex="-1" role="alert">
          {{ imagesExtraParamsError }}
        </div>
      </div>
    </UiCard>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const { form, imagesExtraParamsError, addImagesExtraParam, removeImagesExtraParam } = props.editor
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
