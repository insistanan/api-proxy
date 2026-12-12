<template>
  <section aria-labelledby="global-ai-title">
    <div class="section-heading"><div><h2 id="global-ai-title" class="text-lg font-bold">全局 AI</h2><p class="mt-1 text-sm text-muted-foreground">为内容安全、对话复盘和 Skills、MCP、提示词、备忘录的 AI 搜索提供默认模型。</p></div></div>
    <UiForm @submit.prevent="save">
      <SettingRow v-model="state.enabled" title="启用全局 AI" description="供 AI 搜索使用，也可作为命令安全审核和对话复盘的默认入口。" switch-label="启用全局 AI" />
      <div class="grid gap-4 md:grid-cols-2">
        <UiSelect :model-value="state.protocol" label="默认协议" :items="protocols" item-title="title" item-value="value" :disabled="!state.enabled" @update:model-value="changeProtocol" />
        <UiSelect v-model="state.channelId" label="默认渠道" :items="channelItems" item-title="title" item-value="value" :disabled="!state.enabled" />
      </div>
      <UiSelect :model-value="state.model" label="默认模型（可选）" placeholder="留空使用渠道默认模型" :items="modelItems" searchable editable clearable :disabled="!state.enabled" @update:model-value="state.model = $event ?? ''" />
      <SettingRow v-model="state.retryOnFailure" title="渠道失败后自动重试" description="按同协议的历史成功率选择其他可用渠道模型，最多尝试 4 个渠道。" switch-label="启用失败重试" />
      <UiAlert v-if="notice" :type="notice.type" class="mt-4">{{ notice.message }}</UiAlert>
      <SettingsSaveAction type="submit" :loading="saving" :disabled="!dirty">保存全局 AI 设置</SettingsSaveAction>
    </UiForm>
  </section>
</template>
<script setup lang="ts">
import { computed, onMounted } from 'vue'
import UiForm from '@/shared/ui/form/Form.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import SettingRow from '@/features/settings/components/SettingRow.vue'
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import type { GlobalAISettings } from '@/types/settings'
import type { useGlobalAISettings } from '@/features/settings/composables/useGlobalAISettings'
type GlobalAIEditor = ReturnType<typeof useGlobalAISettings>
const props = defineProps<{ editor: GlobalAIEditor; saving: boolean }>()
const editor = props.editor
const state = editor.value
const { notice, dirty, save } = editor
const protocols = [{ title: 'Chat Completions', value: 'chat' }, { title: 'Messages', value: 'messages' }, { title: 'Responses', value: 'responses' }, { title: 'Gemini', value: 'gemini' }]
const channelItems = computed(() => {
  const items = editor.protocolChannels.value.map(channel => ({ title: `${channel.name}${channel.defaultModel ? ` · ${channel.defaultModel}` : ''}`, value: channel.id }))
  const selected = editor.value.value.channelId
  if (selected && !items.some(item => item.value === selected)) items.unshift({ title: `${selected}（当前不可用）`, value: selected })
  return items
})
const modelItems = computed(() => editor.protocolChannels.value.find(channel => channel.id === state.value.channelId)?.models ?? [])
function changeProtocol(protocol: GlobalAISettings['protocol']) {
  if (protocol === state.value.protocol) return
  state.value.protocol = protocol
  state.value.channelId = ''
  state.value.model = ''
}
onMounted(() => { void editor.loadChannels() })
</script>
