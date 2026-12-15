<template>
  <AppDialog
    :model-value="modelValue"
    :title="entry ? '编辑提示词' : '新建提示词'"
    size="lg"
    :busy="saving"
    :confirm="{
      text: '保存提示词',
      loading: saving,
      disabled: !dirty || !draft.title.trim() || [...draft.title.trim()].length > 200 || !draft.content.trim()
    }"
    @update:model-value="close"
    @confirm="save"
  >
    <div class="space-y-4">
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <UiInput
        v-model="draft.title"
        :disabled="saving"
        label="标题"
        placeholder="例如：Go 代码审查"
        :hint="`${[...draft.title.trim()].length} / 200 字符`"
        :error-messages="[...draft.title.trim()].length > 200 ? '标题最多 200 个字符' : undefined"
      />
      <UiInput
        v-model="tagsText"
        :disabled="saving"
        label="标签（可选，用中文或英文逗号分隔）"
        placeholder="代码审查，Go"
      />
      <UiTextarea v-model="draft.content" :disabled="saving" label="提示词正文" :rows="14" spellcheck="false" />
      <details v-if="draft.content" class="text-sm">
        <summary class="text-primary">预览正文</summary>
        <p class="mt-2 max-h-60 overflow-auto whitespace-pre-wrap [overflow-wrap:anywhere]">{{ draft.content }}</p>
      </details>
      <label class="flex min-h-11 items-center gap-2 text-sm"
        ><input
          v-model="draft.pinned"
          :disabled="saving"
          type="checkbox"
          class="size-4 accent-primary"
        />优先展示（可多条，排在未标记之前）</label
      >
    </div>
  </AppDialog>
  <DraftGuard :dirty="modelValue && dirty" :busy="saving" guard-updates />
  <ConfirmDialog v-bind="confirmDialog" />
</template>
<script setup lang="ts">
import { ref, watch } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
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
const tagsText = ref(''),
  saving = ref(false),
  error = ref('')
const { dirty, markSaved } = useDraftSnapshot(() => [draft.value, tagsText.value])
const { askConfirm, dialog: confirmDialog } = useConfirm()
const { showToast } = useToast()
watch(
  () => props.modelValue,
  open => {
    if (!open) return
    const entry = props.entry
    draft.value = entry
      ? { title: entry.title, content: entry.content, tags: [...entry.tags], pinned: entry.pinned }
      : { title: '', content: '', tags: [], pinned: false }
    tagsText.value = draft.value.tags.join('，')
    error.value = ''
    markSaved()
  },
  { immediate: true }
)
function close(value: boolean) {
  if (value || saving.value) return
  if (!dirty.value) {
    emit('update:modelValue', false)
    return
  }
  askConfirm({
    message: '放弃未保存的提示词修改？',
    confirmText: '放弃修改',
    action: () => emit('update:modelValue', false)
  })
}
async function save() {
  if (saving.value) return
  saving.value = true
  error.value = ''
  try {
    const input = {
      ...validatePrompt({
        ...draft.value,
        tags: tagsText.value
          .split(/[,，]/)
          .map(tag => tag.trim())
          .filter(Boolean)
      }),
      pinned: draft.value.pinned
    }
    const entry = props.entry ? await promptsApi.update({ ...props.entry, ...input }) : await promptsApi.create(input)
    markSaved()
    emit('saved', entry)
    emit('update:modelValue', false)
    showToast('提示词已保存', 'success')
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    saving.value = false
  }
}
</script>
