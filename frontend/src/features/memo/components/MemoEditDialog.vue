<template>
  <AppDialog
    :model-value="modelValue"
    :title="entry ? '编辑卡片' : kind === 'text' ? '新建文本卡片' : '新建待办事项'"
    size="lg"
    :busy="saving"
    :confirm="{ text: '保存', loading: saving, disabled: !dirty || !valid || committed }"
    @update:model-value="close"
    @confirm="save"
  >
    <div
      class="relative space-y-4"
      @dragenter="onDragEnter"
      @dragover="onDragOver"
      @dragleave="onDragLeave"
      @drop="onDrop"
    >
      <UiAlert v-if="committed" type="warning">
        卡片已写入，请返回列表核对。{{ error }}
        <UiButton size="small" variant="text" @click="close(false)">返回列表</UiButton>
      </UiAlert>
      <UiAlert v-else-if="error" type="error">{{ error }}</UiAlert>
      <template v-if="draft.kind === 'todo'">
        <UiInput
          v-model="draft.title"
          label="标题（可选）"
          placeholder="要做什么？"
          :maxlength="200"
          :disabled="saving || committed"
        />
        <div class="grid gap-4 sm:grid-cols-2">
          <UiSelect
            :model-value="draft.category"
            label="分类"
            placeholder="选择或输入分类"
            :items="categories"
            :disabled="saving || committed"
            searchable
            editable
            clearable
            @update:model-value="draft.category = $event ?? ''"
          />
          <UiSelect v-model="draft.status" label="状态" :items="memoStatuses" :disabled="saving || committed">
            <template #item="{ item }"><MemoStatusBadge :status="String(item.value)" /></template>
          </UiSelect>
        </div>
      </template>
      <UiTextarea
        v-model="draft.content"
        :aria-label="draft.kind === 'text' ? '文本内容' : '具体内容'"
        :label="draft.kind === 'todo' ? '具体内容（必填）' : undefined"
        :placeholder="draft.kind === 'text' ? '随手记点什么…' : '填写具体内容…'"
        :rows="10"
        :disabled="saving || committed"
        @paste="paste"
      />
      <div v-if="kept.length || files.length" class="space-y-3">
        <p class="text-sm text-muted-foreground">
          附件 {{ kept.length + files.length }} 个{{ !committed ? ' · 保存卡片后生效' : '' }}
        </p>
        <div v-for="attachment in kept" :key="attachment.id" class="flex items-start gap-2">
          <MemoAttachment v-if="entry" class="min-w-0 flex-1" :entry-id="entry.id" :attachment="attachment" />
          <TooltipButton
            text="移除附件"
            icon="mdi-close"
            :aria-label="`移除 ${attachment.name}`"
            :disabled="saving || committed"
            @click="kept = kept.filter(item => item.id !== attachment.id)"
          />
        </div>
        <div
          v-for="(file, index) in files"
          :key="index"
          class="flex items-center gap-2 rounded-control bg-muted/40 p-3"
        >
          <img
            v-if="file.preview"
            :src="file.preview"
            :alt="file.file.name"
            class="size-16 rounded-control object-cover"
          />
          <Icon v-else icon="mdi-paperclip" :size="20" class="text-muted-foreground" />
          <div class="min-w-0 flex-1">
            <p class="truncate text-sm">{{ file.file.name }}</p>
            <p class="text-xs text-muted-foreground">{{ formatBytes(file.file.size) }}</p>
          </div>
          <TooltipButton
            text="移除附件"
            icon="mdi-close"
            :aria-label="`移除 ${file.file.name}`"
            :disabled="saving || committed"
            @click="removeFile(index)"
          />
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-3">
        <UiButton
          prepend-icon="mdi-paperclip"
          variant="outlined"
          :disabled="saving || committed"
          @click="fileInput?.click()"
          >添加附件</UiButton
        >
        <input
          ref="fileInput"
          type="file"
          multiple
          :accept="memoAccept"
          class="hidden"
          aria-label="选择附件"
          :disabled="saving || committed"
          @change="chooseFiles"
        />
        <p class="text-xs text-muted-foreground">
          图片、Markdown、Word、Excel、PowerPoint、MP3、MP4、HTML · 最多 20 个，单个 100 MiB · 可直接拖拽
        </p>
      </div>
      <div
        v-if="dragging"
        class="pointer-events-none absolute inset-0 z-10 flex items-center justify-center rounded-control border-2 border-dashed border-primary bg-background/85 text-sm font-medium text-primary"
      >
        松开以添加附件
      </div>
    </div>
  </AppDialog>
  <DraftGuard :dirty="modelValue && dirty && !committed" :busy="saving" guard-updates />
  <ConfirmDialog v-bind="confirmDialog" />
</template>
<script setup lang="ts">
import { computed, onScopeDispose, ref, watch } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { formatBytes } from '@/shared/utils/format'
import { memoApi } from '@/api/memo'
import { memoAccept, memoStatuses } from '@/features/memo/status'
import MemoAttachment from '@/features/memo/components/MemoAttachment.vue'
import MemoStatusBadge from '@/features/memo/components/MemoStatusBadge.vue'
import type { MemoAttachment as Attachment, MemoEntry, MemoInput, MemoKind } from '@/types/memo'

const props = defineProps<{ modelValue: boolean; entry: MemoEntry | null; kind: MemoKind; categories: string[] }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; saved: [entry: MemoEntry]; reload: [] }>()
const draft = ref<MemoInput>({
  kind: props.kind,
  title: '',
  category: '',
  content: '',
  status: props.kind === 'todo' ? 'pending' : ''
})
const kept = ref<Attachment[]>([]),
  files = ref<{ file: File; preview: string }[]>([])
const error = ref(''),
  saving = ref(false),
  committed = ref(false),
  fileInput = ref<HTMLInputElement>()
const dragging = ref(false)
const writes = useLatestLoad(saving)
const { dirty, markSaved } = useDraftSnapshot(() => [
  draft.value,
  kept.value.map(item => item.id),
  files.value.map(item => [item.file.name, item.file.size, item.file.lastModified])
])
const { askConfirm, dialog: confirmDialog } = useConfirm()
const { showToast } = useToast()
const valid = computed(() =>
  draft.value.kind === 'text'
    ? !!draft.value.content.trim() || kept.value.length + files.value.length > 0
    : !!draft.value.content.trim()
)
watch(
  () => props.modelValue,
  open => {
    if (!open) return
    const entry = props.entry
    draft.value = entry
      ? { kind: entry.kind, title: entry.title, category: entry.category, content: entry.content, status: entry.status }
      : { kind: props.kind, title: '', category: '', content: '', status: props.kind === 'todo' ? 'pending' : '' }
    kept.value = entry ? [...entry.attachments] : []
    clearFiles()
    error.value = ''
    committed.value = false
    dragging.value = false
    markSaved()
  },
  { immediate: true }
)
function clearFiles() {
  for (const item of files.value) if (item.preview) URL.revokeObjectURL(item.preview)
  files.value = []
}
function removeFile(index: number) {
  const [item] = files.value.splice(index, 1)
  if (item?.preview) URL.revokeObjectURL(item.preview)
}
function addFiles(incoming: File[]) {
  if (!incoming.length || saving.value || committed.value) return
  error.value = ''
  if (kept.value.length + files.value.length + incoming.length > 20) {
    showToast('每张卡片最多 20 个附件', 'error')
    return
  }
  const allowed = memoAccept.split(',')
  const unsupported = incoming.filter(
    file => !allowed.includes(file.name.slice(file.name.lastIndexOf('.')).toLowerCase())
  )
  if (unsupported.length) {
    const names = unsupported.map(file => file.name)
    showToast(
      `不支持的附件类型：${names.slice(0, 3).join('、')}${names.length > 3 ? ` 等 ${names.length} 个文件` : ''}`,
      'error'
    )
    return
  }
  const oversized = incoming.find(file => file.size > 100 * 1024 * 1024)
  if (oversized) {
    showToast(`附件超过 100 MiB：${oversized.name}`, 'error')
    return
  }
  const total = [...files.value.map(item => item.file), ...incoming].reduce((sum, file) => sum + file.size, 0)
  if (total > 250 * 1024 * 1024) {
    showToast('单次添加的附件总大小不能超过 250 MiB', 'error')
    return
  }
  files.value.push(
    ...incoming.map(file => ({ file, preview: file.type.startsWith('image/') ? URL.createObjectURL(file) : '' }))
  )
}
function hasFiles(event: DragEvent) {
  return Array.from(event.dataTransfer?.types ?? []).includes('Files')
}
function onDragEnter(event: DragEvent) {
  if (!hasFiles(event) || saving.value || committed.value) return
  event.preventDefault()
  dragging.value = true
}
function onDragOver(event: DragEvent) {
  if (!hasFiles(event)) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy'
}
function onDragLeave(event: DragEvent) {
  if (!hasFiles(event)) return
  const current = event.currentTarget as HTMLElement | null
  if (current && event.relatedTarget instanceof Node && current.contains(event.relatedTarget)) return
  dragging.value = false
}
function onDrop(event: DragEvent) {
  if (!hasFiles(event)) return
  event.preventDefault()
  dragging.value = false
  if (saving.value || committed.value) return
  addFiles(Array.from(event.dataTransfer?.files ?? []))
}
function chooseFiles(event: Event) {
  const input = event.target as HTMLInputElement
  addFiles(Array.from(input.files ?? []))
  input.value = ''
}
function paste(event: ClipboardEvent) {
  const incoming = Array.from(event.clipboardData?.files ?? [])
  if (incoming.length) {
    event.preventDefault()
    addFiles(incoming)
  }
}
function close(value: boolean) {
  if (value || saving.value) return
  if (!dirty.value || committed.value) {
    emit('update:modelValue', false)
    return
  }
  askConfirm({
    message: '放弃未保存的卡片修改？',
    confirmText: '放弃修改',
    action: () => emit('update:modelValue', false)
  })
}
async function save() {
  if (saving.value || !valid.value || committed.value) return
  error.value = ''
  return writes.run(
    signal =>
      memoApi.save(
        props.entry?.id,
        {
          ...draft.value,
          category: draft.value.category ?? '',
          revision: props.entry?.revision ?? '',
          keepAttachments: kept.value.map(item => item.id)
        },
        files.value.map(item => item.file),
        signal
      ),
    result => {
      markSaved()
      emit('saved', result)
      emit('update:modelValue', false)
      showToast('卡片已保存', 'success')
    },
    cause => {
      error.value = apiErrorText(cause)
      if (cause instanceof ApiError && cause.committed) {
        committed.value = true
        emit('reload')
      }
    }
  )
}
onScopeDispose(clearFiles)
</script>
