<template>
  <section aria-labelledby="global-ai-title">
    <div class="section-heading">
      <div>
        <h2 id="global-ai-title" class="text-lg font-bold">全局 AI</h2>
        <p class="mt-1 text-sm text-muted-foreground">
          为内容安全、对话复盘和 Skills、MCP、提示词、备忘录的 AI 搜索提供默认模型。
        </p>
      </div>
    </div>
    <UiForm @submit.prevent="save">
      <SettingRow
        v-model="state.enabled"
        title="启用全局 AI"
        description="为智能搜索、命令安全审核和对话复盘提供默认模型。"
        switch-label="启用全局 AI"
      />
      <p v-if="loading" role="status" class="my-4 text-sm">正在读取可用渠道…</p>
      <UiAlert v-else-if="channelError" type="error" class="my-4"
        >{{ channelError }}<UiButton variant="text" @click="editor.loadChannels">重新读取</UiButton></UiAlert
      >
      <div v-else class="my-4 space-y-3">
        <ChannelPicker
          v-model="state.channelId"
          v-model:selected-model="state.model"
          :selected-protocol="state.protocol"
          :options="availableChannels"
          :disabled="!state.enabled"
          label="默认渠道"
          model-label="默认模型（可选）"
          show-model
          @update:selected-protocol="changeProtocol"
          @valid="valid = $event"
        />
        <p class="text-sm text-muted-foreground">模型 · {{ state.model || '继承渠道默认模型' }}</p>
      </div>
      <SettingRow
        v-model="state.retryOnFailure"
        title="渠道失败后自动重试"
        description="按同协议的历史成功率选择其他可用渠道模型，最多尝试 4 个渠道。"
        switch-label="启用失败重试"
      />
      <UiAlert v-if="notice" :type="notice.type" class="mt-4">{{ notice.message }}</UiAlert>
      <SettingsSaveAction
        type="submit"
        :loading="saving"
        :disabled="!dirty || (state.enabled && (loading || !!channelError || !valid))"
        >保存全局 AI 设置</SettingsSaveAction
      >
    </UiForm>
    <SearchLibrary class="mt-6" />
  </section>
</template>
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import UiForm from '@/shared/ui/form/Form.vue'
import ChannelPicker from '@/shared/components/domain/ChannelPicker.vue'
import SearchLibrary from '@/shared/components/ai/SearchLibrary.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import SettingRow from '@/features/settings/components/SettingRow.vue'
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import type { GlobalAISettings } from '@/types/settings'
import type { useGlobalAISettings } from '@/features/settings/composables/useGlobalAISettings'
type GlobalAIEditor = ReturnType<typeof useGlobalAISettings>
const props = defineProps<{ editor: GlobalAIEditor; saving: boolean }>()
const editor = props.editor
const state = editor.value
const { notice, dirty, save, loading, channelError } = editor
const valid = ref(false)
const protocols: GlobalAISettings['protocol'][] = ['chat', 'messages', 'responses', 'gemini']
const availableChannels = computed(() =>
  editor.channels.value.filter(channel => protocols.some(kind => kind === channel.kind))
)
function changeProtocol(protocol: string) {
  const kind = protocols.find(item => item === protocol)
  if (kind) state.value.protocol = kind
}
onMounted(() => {
  void editor.loadChannels()
})
</script>
