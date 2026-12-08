<template>
  <AppDialog :model-value="modelValue" :title="entry ? '编辑提示词' : '新建提示词'" size="lg" :busy="saving" @update:model-value="close">
    <div class="space-y-4">
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <UiInput v-model="draft.title" label="标题" placeholder="例如：Go 代码审查" :hint="`${[...draft.title.trim()].length} / 200 字符`" :error-messages="[...draft.title.trim()].length > 200 ? '标题最多 200 个字符' : undefined" />
      <UiInput v-model="tagsText" label="标签（可选，用中文或英文逗号分隔）" placeholder="代码审查，Go" />
      <UiTextarea v-model="draft.content" label="提示词正文" :rows="14" spellcheck="false" />
      <label class="flex min-h-11 items-center gap-2 text-sm"><input v-model="draft.pinned" type="checkbox" class="size-4 accent-primary" />置顶这条提示词</label>
    </div>
    <template #actions>
      <UiButton variant="text" :disabled="saving" @click="close(false)">取消</UiButton>
      <UiButton color="primary" :loading="saving" :disabled="!dirty || !draft.title.trim() || [...draft.title.trim()].length > 200 || !draft.content.trim()" @click="save">保存提示词</UiButton>
    </template>
  </AppDialog>
  <DraftGuard :dirty="modelValue && dirty" :busy="saving" guard-updates />
  <ConfirmDialog :model-value="pending !== null" :message="pending?.message ?? ''" :confirm-text="pending?.confirmText" @update:model-value="cancelConfirm" @confirm="acceptConfirm" />
</template>
<script setup lang="ts">
import { ref, watch } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { promptsApi } from '@/api/prompts'
import { validatePrompt } from '@/features/extensions/prompts/utils/promptShare'
import type { PromptSnippet, PromptSnippetInput } from '@/types/prompt-library'

const props = defineProps<{ modelValue: boolean; entry: PromptSnippet | null }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; saved: [entry: PromptSnippet] }>()
const draft = ref<PromptSnippetInput>({ title: '', content: '', tags: [], pinned: false })
const tagsText = ref(''), saving = ref(false), error = ref('')
const { dirty, markSaved } = useDraftSnapshot(() => [draft.value, tagsText.value])
const { pending, askConfirm, acceptConfirm, cancelConfirm } = useConfirm()
const { showToast } = useToast()
watch(() => props.modelValue, open => {
  if (!open) return
  const entry = props.entry
  draft.value = entry ? { title: entry.title, content: entry.content, tags: [...entry.tags], pinned: entry.pinned } : { title: '', content: '', tags: [], pinned: false }
  tagsText.value = draft.value.tags.join('，'); error.value = ''; markSaved()
}, { immediate: true })
function close(value: boolean) {
  if (value || saving.value) return
  if (!dirty.value) { emit('update:modelValue', false); return }
  askConfirm({ message: '放弃未保存的提示词修改？', confirmText: '放弃修改', action: () => emit('update:modelValue', false) })
}
async function save() {
  if (saving.value) return
  saving.value = true; error.value = ''
  try {
    const input = { ...validatePrompt({ ...draft.value, tags: tagsText.value.split(/[,，]/).map(tag => tag.trim()).filter(Boolean) }), pinned: draft.value.pinned }
    const entry = props.entry ? await promptsApi.update({ ...props.entry, ...input }) : await promptsApi.create(input)
    markSaved(); emit('saved', entry); emit('update:modelValue', false); showToast('提示词已保存', 'success')
  } catch (cause) { error.value = apiErrorText(cause) }
  finally { saving.value = false }
}
</script>
