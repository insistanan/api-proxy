<template>
  <AppDialog
    :model-value="modelValue"
    title="批量修改标签"
    size="sm"
    :busy="busy"
    :confirm="{
      text: clearTags ? '清空全部标签' : '替换标签',
      disabled: !entries.length || (!clearTags && !tags.length)
    }"
    @update:model-value="close"
    @confirm="save"
  >
    <div class="space-y-4">
      <UiAlert v-if="error" type="error" class="whitespace-pre-wrap break-words">{{ error }}</UiAlert>
      <p class="text-sm text-muted-foreground">
        {{
          clearTags
            ? `将清空所选 ${entries.length} 条提示词的全部标签。`
            : `将替换所选 ${entries.length} 条提示词的全部标签。`
        }}
      </p>
      <label class="flex min-h-9 items-center gap-2 text-sm">
        <input
          v-model="clearTags"
          type="checkbox"
          aria-label="清除所选提示词的全部标签"
          class="size-4 accent-primary"
          :disabled="busy"
        />
        清除所选条目的全部标签
      </label>
      <UiInput
        v-if="!clearTags"
        v-model="tagsText"
        label="标签（用中文或英文逗号分隔）"
        aria-label="标签（用中文或英文逗号分隔）"
        placeholder="代码审查，Go"
        :disabled="busy"
      />
    </div>
  </AppDialog>
  <DraftGuard :dirty="modelValue && dirty" :busy="busy" guard-updates />
  <ConfirmDialog v-bind="confirmDialog" />
</template>
<script setup lang="ts">
import { computed, ref } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import type { PromptSnippet } from '@/types/prompt-library'

const props = defineProps<{ modelValue: boolean; entries: PromptSnippet[]; busy: boolean; error: string }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; save: [tags: string[]] }>()
const initialTags = props.entries[0]?.tags ?? []
const tagsText = ref(
  props.entries.every(
    entry => entry.tags.length === initialTags.length && entry.tags.every(tag => initialTags.includes(tag))
  )
    ? initialTags.join('，')
    : ''
)
const clearTags = ref(false)
const tags = computed(() =>
  tagsText.value
    .split(/[,，]/)
    .map(tag => tag.trim())
    .filter(Boolean)
)
const { dirty, markSaved } = useDraftSnapshot(() => [tagsText.value, clearTags.value])
markSaved()
const { askConfirm, dialog: confirmDialog } = useConfirm()
function close(open: boolean) {
  if (open || props.busy) return
  if (!dirty.value) {
    emit('update:modelValue', false)
    return
  }
  askConfirm({
    message: '放弃未保存的标签修改？',
    confirmText: '放弃修改',
    action: () => emit('update:modelValue', false)
  })
}
function save() {
  if (props.busy || !props.entries.length) return
  if (clearTags.value) {
    askConfirm({
      message: `清空这 ${props.entries.length} 条提示词的全部标签？正文不变。`,
      confirmText: '清空标签',
      action: () => emit('save', [])
    })
  } else if (tags.value.length) emit('save', tags.value)
}
</script>
