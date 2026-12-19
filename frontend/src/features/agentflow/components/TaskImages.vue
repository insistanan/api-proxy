<template>
  <div ref="container" class="nodrag nowheel nopan flex flex-wrap items-center gap-2">
    <div v-for="(id, index) in modelValue" :key="id" class="relative" :class="gallery ? 'h-20 w-28' : 'size-12'">
      <UiButton
        v-if="urls[id]"
        variant="text"
        class="size-full overflow-hidden rounded-control border border-border bg-background p-0 hover:border-primary"
        :height="gallery ? 80 : 48"
        :aria-label="`预览图片 ${index + 1}`"
        @click="preview = urls[id]"
      >
        <img :src="urls[id]" :alt="`任务参考图片 ${index + 1}`" class="size-full object-contain" />
      </UiButton>
      <button
        v-else-if="failed.has(id)"
        type="button"
        class="size-full rounded-control border border-warning/40 bg-warning/5 text-xs text-warning"
        :aria-label="`重新加载图片 ${index + 1}`"
        @click="loadImage(id)"
      >
        加载失败<br />点击重试
      </button>
      <span v-else class="grid size-full place-items-center rounded-control bg-muted text-xs text-muted-foreground">
        加载中
      </span>
      <UiButton
        v-if="!readonly"
        :disabled="busy"
        size="x-small"
        icon="mdi-close"
        color="error"
        class="absolute -top-1 -right-1"
        :aria-label="`移除图片 ${index + 1}`"
        @click="
          emit(
            'update:modelValue',
            modelValue.filter(value => value !== id)
          )
        "
      />
    </div>
    <template v-if="!readonly">
      <input ref="picker" type="file" class="hidden" multiple accept="image/png,image/jpeg" @change="onSelect" />
      <UiButton
        size="x-small"
        variant="tonal"
        :disabled="busy || modelValue.length >= 8"
        prepend-icon="mdi-image"
        @click="picker?.click()"
      >
        {{ busy ? '上传中' : '添加图片' }}
      </UiButton>
    </template>
    <AppDialog :model-value="!!preview" title="参考图片" size="lg" @update:model-value="preview = ''">
      <img v-if="preview" :src="preview" alt="参考图片预览" class="mx-auto max-h-[70vh] max-w-full object-contain" />
    </AppDialog>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onScopeDispose, reactive, ref, watch } from 'vue'
import { agentFlowApi } from '@/api/agent-flow'
import UiButton from '@/shared/ui/button/Button.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'

const props = defineProps<{ modelValue: string[]; readonly?: boolean; gallery?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: string[]]; busy: [value: boolean] }>()
const picker = ref<HTMLInputElement>()
const preview = ref('')
const urls = reactive<Record<string, string>>({})
const failed = reactive(new Set<string>())
const busy = ref(false)
const { showToast } = useToast()
const inflight = new Map<string, AbortController>()
const uploads = new AbortController()
const container = ref<HTMLElement>()
const visible = ref(!props.gallery)
let observer: InstanceType<typeof window.IntersectionObserver> | undefined

onMounted(() => {
  if (!props.gallery || !container.value) return
  if (!window.IntersectionObserver) {
    visible.value = true
    return
  }
  observer = new window.IntersectionObserver(
    entries => {
      if (!entries.some(entry => entry.isIntersecting)) return
      visible.value = true
      observer?.disconnect()
    },
    { rootMargin: '250px' }
  )
  observer.observe(container.value)
})

watch(
  (): string[] => (visible.value ? props.modelValue : []),
  ids => {
    for (const [id, url] of Object.entries(urls)) {
      if (ids.includes(id)) continue
      URL.revokeObjectURL(url)
      delete urls[id]
    }
    for (const [id, controller] of inflight) {
      if (!ids.includes(id)) {
        controller.abort()
        inflight.delete(id)
      }
    }
    for (const id of failed) {
      if (!ids.includes(id)) failed.delete(id)
    }
    for (const id of ids) {
      if (!failed.has(id)) void loadImage(id)
    }
  },
  { immediate: true }
)

async function loadImage(id: string) {
  if (urls[id] || inflight.has(id)) return
  const controller = new AbortController()
  failed.delete(id)
  inflight.set(id, controller)
  try {
    const blob = await agentFlowApi.image(id, controller.signal)
    if (!controller.signal.aborted) urls[id] = URL.createObjectURL(blob)
  } catch (error) {
    if (controller.signal.aborted) return
    failed.add(id)
    showToast(apiErrorText(error), 'error')
  } finally {
    if (inflight.get(id) === controller) inflight.delete(id)
  }
}

async function add(files: File[]) {
  if (props.readonly || busy.value || !files.length) return
  if (files.length + props.modelValue.length > 8) return showToast('每个任务最多 8 张图片', 'warning')
  busy.value = true
  emit('busy', true)
  try {
    const next = new Set(props.modelValue)
    for (const file of files) {
      if (!['image/png', 'image/jpeg'].includes(file.type) || file.size > 10 * 1024 * 1024) {
        throw new Error('请选择 10 MiB 以内的 PNG 或 JPEG 图片')
      }
      const result = await agentFlowApi.uploadImage(file, uploads.signal)
      if (uploads.signal.aborted) return
      if (!result?.id) throw new Error('未收到图片编号，请重新添加图片')
      next.add(result.id)
      emit('update:modelValue', [...next])
    }
  } catch (error) {
    if (!uploads.signal.aborted) showToast(apiErrorText(error), 'error')
  } finally {
    busy.value = false
    if (!uploads.signal.aborted) emit('busy', false)
  }
}

function onSelect() {
  if (!picker.value) return
  void add(Array.from(picker.value.files ?? []))
  picker.value.value = ''
}

onScopeDispose(() => {
  observer?.disconnect()
  uploads.abort()
  for (const controller of inflight.values()) controller.abort()
  for (const url of Object.values(urls)) URL.revokeObjectURL(url)
})
defineExpose({ add })
</script>
