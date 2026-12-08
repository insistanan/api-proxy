<template>
  <div class="min-w-0 col-span-12">
    <UiCard variant="outlined" rounded="lg">
      <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center justify-between p-4 pb-2">
        <div class="flex items-center gap-2">
          <UiIcon color="primary">mdi-code-json</UiIcon>
          <span class="text-base font-bold">自定义上游参数</span>
          <HelpTip
            label="自定义上游参数说明"
            text="按上游协议选择参数，也可直接输入点号路径。同名字段覆盖客户端值，在协议转换后写入。model、stream、消息体和工具列表等由网关控制。值支持 JSON，纯文本按字符串发送；候选值需上游模型支持。"
          />
        </div>
        <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="addExtraParam">
          添加
        </UiButton>
      </div>
      <div class="p-4 pt-2">
        <ParameterEditor
          v-model="form.extraParams"
          :presets="presets"
          :error="extraParamsError"
          @change="extraParamsError = ''"
          @remove="removeExtraParam"
        />
        <p v-if="!form.extraParams.length" class="text-xs text-muted-foreground">暂无参数，点击添加</p>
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
import { channelParamPresets } from '@/features/channels/utils/channelParamPresets'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const { form, extraParamsError, addExtraParam, removeExtraParam } = props.editor
const presets = computed(() => channelParamPresets(form.serviceType))
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
