<template>
  <AppDialog
    :model-value="modelValue"
    title="分享提示词"
    :description="`已选择 ${prompts.length} 条，保留标题、正文和标签。`"
    size="lg"
    @update:model-value="$emit('update:modelValue', $event)"
  >
    <div class="space-y-4">
      <p class="text-sm text-muted-foreground">
        分享前请确认内容不含密钥或隐私。接收方可在提示词库中粘贴分享码或导入文件。
      </p>
      <details class="text-sm">
        <summary class="text-primary">核对分享内容（{{ prompts.length }} 条）</summary>
        <div class="max-h-64 divide-y divide-border overflow-auto">
          <div v-for="(prompt, index) in prompts" :key="index" class="py-2 [overflow-wrap:anywhere]">
            <strong>{{ prompt.title }}</strong> · {{ prompt.tags.join('、') }}
            <p class="whitespace-pre-wrap">{{ prompt.content }}</p>
          </div>
        </div>
      </details>
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <p v-if="generating" role="status" class="text-sm text-muted-foreground">正在生成分享码…</p>
      <UiTextarea v-else-if="code" :model-value="code" label="分享码" :rows="5" readonly spellcheck="false" />
      <p v-if="code.length > 50000" class="text-sm text-muted-foreground">分享码较长，建议下载文件后发送。</p>
    </div>
    <template #actions>
      <UiButton :disabled="!json" @click="download">下载 JSON 文件</UiButton>
      <UiButton color="primary" :disabled="!code" :loading="generating" @click="copyText(code, '分享码已复制')"
        >复制分享码</UiButton
      >
    </template>
  </AppDialog>
</template>
<script setup lang="ts">
import { ref, watch } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { downloadBlob } from '@/shared/utils/download'
import { prepareShare } from '@/features/extensions/prompts/utils/promptShare'
import type { SharedPrompt } from '@/types/prompt-library'
const props = defineProps<{ modelValue: boolean; prompts: SharedPrompt[] }>()
defineEmits<{ 'update:modelValue': [value: boolean] }>()
const json = ref(''),
  code = ref(''),
  error = ref(''),
  generating = ref(false)
const { copyText } = useClipboard()
watch(
  () => props.modelValue,
  async (open, _, onCleanup) => {
    let active = true
    onCleanup(() => {
      active = false
    })
    json.value = ''
    code.value = ''
    error.value = ''
    generating.value = false
    if (!open) return
    generating.value = true
    try {
      const packet = prepareShare(props.prompts)
      json.value = packet.json
      const result = await packet.encode()
      if (active) code.value = result
    } catch (cause) {
      if (active) error.value = cause instanceof Error ? cause.message : String(cause)
    } finally {
      if (active) generating.value = false
    }
  },
  { immediate: true }
)
function download() {
  const title =
    props.prompts.length === 1
      ? [...props.prompts[0].title]
          .map(char => (char.charCodeAt(0) < 32 || '<>:"/\\|?*'.includes(char) ? '_' : char))
          .join('')
          .slice(0, 80)
          .replace(/[. ]+$/, '')
      : `prompts-${new Date().toISOString().slice(0, 10)}`
  downloadBlob(`${title || 'prompt'}.json`, new Blob([json.value], { type: 'application/json;charset=utf-8' }))
}
</script>
