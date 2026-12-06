<template>
  <div class="min-w-0 col-span-12">
    <UiCard variant="outlined" rounded="lg">
      <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center justify-between p-4 pb-2">
        <div class="flex items-center gap-2">
          <UiIcon color="primary">mdi-code-json</UiIcon>
          <span class="text-base font-bold">自定义上游参数</span>
        </div>
        <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="addExtraParam">
          添加
        </UiButton>
      </div>
      <div class="p-4 pt-2">
        <p class="text-sm text-muted-foreground mb-3">参数名是上游请求体里的字段路径，用点号表示嵌套（如 generationConfig.topK）；同名字段覆盖客户端传入的值，在协议转换之后写入。model、stream、messages、input、contents、system、tools 等由网关控制，不能设置。值支持 JSON 类型，纯文本按字符串发送。</p>
        <div v-if="form.extraParams.length" class="flex flex-col gap-3">
          <div
            v-for="(row, index) in form.extraParams"
            :key="index"
            class="flex items-center gap-2"
          >
            <UiInput
              v-model="row.key"
              label="参数名"
              placeholder="例如：seed 或 generationConfig.topK"
              variant="outlined"
              density="comfortable"
              hide-details
              class="flex-1-1"
              @update:model-value="extraParamsError = ''"
            />
            <UiInput
              v-model="row.value"
              label="参数值"
              placeholder="例如：40 或 &quot;auto&quot;"
              variant="outlined"
              density="comfortable"
              hide-details
              class="flex-1-1"
              @update:model-value="extraParamsError = ''"
            />
            <UiButton
              size="small"
              color="error"
              icon
              variant="text"
              title="删除参数"
              @click="removeExtraParam(index)"
            >
              <UiIcon size="small" color="error">mdi-delete</UiIcon>
            </UiButton>
          </div>
        </div>
        <div v-if="extraParamsError" class="text-destructive text-xs mt-2" data-form-error="true" tabindex="-1" role="alert">
          {{ extraParamsError }}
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
const { form, extraParamsError, addExtraParam, removeExtraParam } = props.editor
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
