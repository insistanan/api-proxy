<template>
  <div class="min-w-0 col-span-12">
    <UiCard variant="outlined" rounded="lg">
      <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center justify-between p-4 pb-2">
        <div class="flex items-center gap-2">
          <UiIcon color="primary">mdi-code-json</UiIcon>
          <span class="text-base font-bold">自定义请求参数（仅 Images API）</span>
          <HelpTip
            label="自定义图片参数说明"
            text="选择常见图片参数或直接输入自定义名称。同名字段覆盖客户端值，model、stream 由专用设置控制。值支持 JSON，纯文本按字符串发送；候选值需图片模型支持。Responses API 不使用这些参数，图片模型通过模型重定向设置。"
          />
        </div>
        <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="addImagesExtraParam">
          添加
        </UiButton>
      </div>
      <div class="p-4 pt-2">
        <p v-if="form.serviceType === 'responses'" class="mb-3 text-xs text-muted-foreground">当前协议不使用这些参数，仅保存配置。</p>
        <ParameterEditor
          v-model="form.imagesExtraParams"
          :presets="imagesParamPresets"
          :error="imagesExtraParamsError"
          @change="imagesExtraParamsError = ''"
          @remove="removeImagesExtraParam"
        />
        <p v-if="!form.imagesExtraParams.length" class="text-xs text-muted-foreground">暂无参数，点击添加</p>
      </div>
    </UiCard>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import ParameterEditor from '@/shared/components/data/ParameterEditor.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import HelpTip from '@/shared/ui/overlay/HelpTip.vue'
import { imagesParamPresets } from '@/features/channels/utils/channelParamPresets'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const { form, imagesExtraParamsError, addImagesExtraParam, removeImagesExtraParam } = props.editor
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
