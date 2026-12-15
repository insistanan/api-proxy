<template>
  <div class="min-w-0 space-y-2">
    <button
      v-if="image && !imageUrl"
      type="button"
      class="block w-full overflow-hidden rounded-control bg-muted/30 text-left focus-visible:ring-2 focus-visible:ring-ring"
      :disabled="busy || !imageUrl"
      :aria-label="`查看图片 ${attachment.name}`"
      @click="previewOpen = true"
    >
      <img
        v-if="imageUrl"
        :src="imageUrl"
        :alt="attachment.name"
        loading="lazy"
        class="max-h-64 w-full object-contain"
      />
      <span v-else class="flex min-h-24 items-center justify-center gap-2 text-sm text-muted-foreground"
        ><Icon icon="mdi-image" :size="20" />{{ error ? '图片加载失败' : '正在加载图片…' }}</span
      >
    </button>
    <div class="flex min-w-0 items-center gap-2 rounded-control bg-muted/40 px-3 py-2">
      <Icon :icon="image ? 'mdi-image' : 'mdi-paperclip'" :size="16" class="shrink-0 text-muted-foreground" />
      <button
        type="button"
        class="min-w-0 flex-1 break-all text-left text-sm hover:text-primary"
        :title="attachment.name"
        :disabled="busy || (image && !imageUrl)"
        @click="image ? (previewOpen = true) : open()"
      >
        {{ attachment.name }}
      </button>
      <span class="shrink-0 text-xs text-muted-foreground">{{ formatBytes(attachment.size) }}</span>
      <TooltipButton
        v-if="!image"
        text="在运行程序的电脑上打开"
        icon="mdi-open-in-new"
        aria-label="在运行程序的电脑上打开附件"
        :disabled="busy"
        @click="open"
      />
      <TooltipButton
        text="下载附件"
        icon="mdi-download"
        :aria-label="`下载 ${attachment.name}`"
        :disabled="busy"
        @click="download"
      />
    </div>
    <p v-if="error" role="alert" class="break-words text-xs text-destructive">
      {{ error }} <button v-if="image && !imageUrl" type="button" class="underline" @click="loadImage">重试</button>
    </p>
    <AppDialog v-if="previewOpen" v-model="previewOpen" :title="attachment.name" size="xl">
      <img
        v-if="imageUrl"
        :src="imageUrl"
        :alt="attachment.name"
        class="mx-auto max-h-[75vh] max-w-full object-contain"
      />
      <p v-else class="text-sm text-muted-foreground">{{ error || '正在加载图片…' }}</p>
    </AppDialog>
  </div>
</template>
<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import { memoApi } from '@/api/memo'
import { apiErrorText } from '@/shared/services/http'
import { formatBytes } from '@/shared/utils/format'
import { useToast } from '@/shared/composables/useToast'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { downloadBlob } from '@/shared/utils/download'
import { useAuthStore } from '@/shared/stores/auth'
import type { MemoAttachment } from '@/types/memo'

const props = defineProps<{ entryId: string; attachment: MemoAttachment }>()
const image = computed(() => props.attachment.mediaType.startsWith('image/'))
const imageUrl = ref(''),
  error = ref(''),
  busy = ref(false),
  previewOpen = ref(false)
const operations = useLatestLoad(busy)
const { showToast } = useToast()
const auth = useAuthStore()
function revoke() {
  if (imageUrl.value) URL.revokeObjectURL(imageUrl.value)
  imageUrl.value = ''
  previewOpen.value = false
}
watch(
  () => auth.generation,
  () => {
    operations.invalidate()
    revoke()
    error.value = ''
  },
  { flush: 'sync' }
)
async function blob(signal: AbortSignal) {
  const response = await memoApi.attachment(props.entryId, props.attachment.id, signal)
  const result = await response.blob()
  signal.throwIfAborted()
  return result
}
function run<T>(action: (signal: AbortSignal) => Promise<T>, apply: (result: T) => void) {
  if (busy.value) return
  error.value = ''
  return operations.run(action, apply, cause => {
    error.value = apiErrorText(cause)
  })
}
async function loadImage() {
  if (!image.value) return
  return run(blob, result => {
    revoke()
    imageUrl.value = URL.createObjectURL(result)
  })
}
async function open() {
  return run(
    signal => memoApi.open(props.entryId, props.attachment.id, signal),
    () => {
      showToast('已交给运行程序的电脑上的默认应用打开', 'success')
    }
  )
}
async function download() {
  return run(blob, result => {
    downloadBlob(props.attachment.name, result)
  })
}
onMounted(loadImage)
onScopeDispose(revoke)
</script>
