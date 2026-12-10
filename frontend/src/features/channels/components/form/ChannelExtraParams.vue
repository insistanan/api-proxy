<template>
  <div class="min-w-0 col-span-12">
    <UiCard>
      <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center justify-between p-4 pb-2">
        <div class="flex items-center gap-2">
          <UiIcon color="primary">mdi-code-json</UiIcon>
          <span class="text-base font-bold">{{ images ? '自定义请求参数（仅 Images API）' : '自定义上游参数' }}</span>
          <HelpTip
            :label="images ? '自定义图片参数说明' : '自定义上游参数说明'"
            :text="helpText"
          />
        </div>
        <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="add">
          添加
        </UiButton>
      </div>
      <div class="p-4 pt-2">
        <p v-if="images && form.serviceType === 'responses'" class="mb-3 text-xs text-muted-foreground">当前协议不使用这些参数，仅保存配置。</p>
        <ParameterEditor
          v-model="rows"
          :presets="presets"
          :error="error"
          @change="error = ''"
          @remove="remove"
        />
        <p v-if="!rows.length" class="text-xs text-muted-foreground">暂无参数，点击添加</p>
      </div>
    </UiCard>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import { computed } from 'vue'
import ParameterEditor from '@/shared/components/data/ParameterEditor.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import HelpTip from '@/shared/ui/overlay/HelpTip.vue'
import { channelParamPresets, imagesParamPresets } from '@/features/channels/utils/channelParamPresets'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal>; images?: boolean }>()
const { form } = props.editor
const rowKey = computed(() => props.images ? 'imagesExtraParams' : 'extraParams')
const errorRef = computed(() => props.images ? props.editor.imagesExtraParamsError : props.editor.extraParamsError)
const rows = computed({
  get: () => form[rowKey.value],
  set: value => { form[rowKey.value] = value }
})
const error = computed({
  get: () => errorRef.value.value,
  set: value => { errorRef.value.value = value }
})
const presets = computed(() => props.images ? imagesParamPresets : channelParamPresets(form.serviceType))
const helpText = computed(() => props.images
  ? "选择常见图片参数或直接输入自定义名称。同名字段覆盖客户端值，model、stream 由专用设置控制。值支持 JSON，纯文本按字符串发送；候选值需图片模型支持。Responses API 不使用这些参数，图片模型通过模型重定向设置。"
  : "按上游协议选择参数，也可直接输入点号路径。同名字段覆盖客户端值，在协议转换后写入。model、stream、消息体和工具列表等由网关控制。值支持 JSON，纯文本按字符串发送；候选值需上游模型支持。")
const add = () => (props.images ? props.editor.addImagesExtraParam : props.editor.addExtraParam)()
const remove = (index: number) => (props.images ? props.editor.removeImagesExtraParam : props.editor.removeExtraParam)(index)
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
