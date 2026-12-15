<template>
  <AppDialog
    :model-value="modelValue"
    title="导入提示词"
    description="粘贴分享码、原始 JSON，或选择分享文件。"
    size="lg"
    :busy="busy"
    @update:model-value="close"
  >
    <div class="space-y-4">
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <template v-if="!preview.length">
        <UiTextarea
          :model-value="source"
          label="分享码或 JSON"
          :rows="6"
          spellcheck="false"
          :disabled="busy"
          @update:model-value="chooseText"
        />
        <UiFileInput
          :key="fileKey"
          :model-value="file"
          label="或选择 JSON 文件（最多 8 MiB）"
          accept=".json,application/json"
          :disabled="busy"
          @update:model-value="chooseFile"
        />
      </template>
      <template v-else>
        <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
          <p>共 {{ preview.length }} 条，已选择 {{ chosen.length }} 条；重复条目默认跳过。</p>
          <UiButton variant="text" :disabled="busy" @click="preview = []">重新选择来源</UiButton>
        </div>
        <UiInput v-model="extraTags" label="统一追加标签（可选，用中文或英文逗号分隔）" :disabled="busy" />
        <div class="max-h-80 space-y-2 overflow-y-auto">
          <label
            v-for="(item, index) in preview"
            :key="index"
            class="flex cursor-pointer items-start gap-3 rounded-control border border-border p-3"
          >
            <input
              v-model="item.selected"
              type="checkbox"
              :disabled="busy || item.duplicate"
              :aria-label="`导入 ${item.prompt.title}`"
              class="mt-1 size-4 shrink-0 accent-primary"
            />
            <span class="min-w-0 flex-1">
              <span class="block break-words text-sm font-medium"
                >{{ item.prompt.title }}
                <span v-if="item.duplicate" class="text-muted-foreground">（已存在）</span></span
              >
              <span class="block text-xs text-muted-foreground">{{ item.prompt.tags.join(' · ') || '无标签' }}</span>
              <span class="mt-1 line-clamp-2 whitespace-pre-wrap break-words text-sm text-muted-foreground">{{
                item.prompt.content
              }}</span>
            </span>
          </label>
        </div>
      </template>
    </div>
    <template #actions>
      <UiButton variant="text" :disabled="busy" @click="close(false)">取消</UiButton>
      <UiButton
        v-if="!preview.length"
        color="primary"
        :disabled="!source.trim() && !file"
        :loading="busy"
        @click="parse"
        >预览导入</UiButton
      >
      <UiButton v-else color="primary" :disabled="!chosen.length" :loading="busy" @click="submit"
        >导入 {{ chosen.length }} 条</UiButton
      >
    </template>
  </AppDialog>
  <ConfirmDialog v-bind="confirmDialog" />
  <DraftGuard :dirty="dirty" :busy="busy" guard-updates />
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiFileInput from '@/shared/ui/field/FileInput.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { promptsApi } from '@/api/prompts'
import { apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import { usePromptLibraryStore } from '@/features/extensions/prompts/stores/promptLibrary'
import {
  decodeShare,
  importPreview,
  appendTags,
  MAX_PACKAGE_BYTES
} from '@/features/extensions/prompts/utils/promptShare'

const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()
const store = usePromptLibraryStore(),
  { showToast } = useToast()
const source = ref(''),
  file = ref<File | null>(null),
  extraTags = ref(''),
  error = ref(''),
  busy = ref(false)
const { askConfirm, dialog: confirmDialog } = useConfirm()
const dirty = computed(() => !!(source.value || file.value || extraTags.value))
function close(open: boolean) {
  if (open || busy.value) return
  if (!dirty.value) {
    emit('update:modelValue', false)
    return
  }
  askConfirm({
    message: '放弃本次导入的来源和标签？',
    confirmText: '放弃导入',
    action: () => emit('update:modelValue', false)
  })
}
const fileKey = ref(0)
const preview = ref<ReturnType<typeof importPreview>>([])
const chosen = computed(() => preview.value.filter(item => item.selected))
watch(
  () => props.modelValue,
  open => {
    if (!open) return
    source.value = ''
    file.value = null
    preview.value = []
    extraTags.value = ''
    error.value = ''
  }
)
function chooseFile(value: File | null) {
  file.value = value
  if (value) source.value = ''
}
function chooseText(value: string) {
  source.value = value
  if (file.value) {
    file.value = null
    fileKey.value++
  }
}
async function parse() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    if (file.value && file.value.size > MAX_PACKAGE_BYTES) throw new Error('文件不能超过 8 MiB')
    const text = file.value ? await file.value.text() : source.value
    preview.value = importPreview(await decodeShare(text), store.entries)
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    busy.value = false
  }
}
async function submit() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const tags = extraTags.value
      .split(/[,，]/)
      .map(tag => tag.trim())
      .filter(Boolean)
    const result = await promptsApi.import(chosen.value.map(item => appendTags(item.prompt, tags)))
    result.entries.forEach(store.upsert)
    showToast(`已导入 ${result.added} 条，跳过 ${result.skipped} 条重复提示词`, 'success')
    emit('update:modelValue', false)
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    busy.value = false
  }
}
</script>
