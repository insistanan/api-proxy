<template>
  <div
    class="nodrag nowheel nopan flex min-h-0 flex-1 flex-col"
    @paste="onPaste"
    @dragover.prevent
    @drop.prevent.stop="onDrop"
  >
    <textarea
      v-model="card.content"
      :readonly="readonly"
      aria-label="任务提示词"
      placeholder="输入任务，粘贴或拖入图片"
      class="min-h-12 w-full flex-1 resize-none bg-transparent px-3 py-2 text-sm leading-6 outline-none focus:ring-1 focus:ring-inset focus:ring-primary"
    ></textarea>
    <div class="max-h-28 space-y-1.5 overflow-auto border-t border-border p-2">
      <TaskImages ref="images" v-model="card.images" :readonly="readonly" @busy="value => emit('busy', value)" />
      <div class="flex items-center gap-2">
        <UiButton size="x-small" variant="tonal" prepend-icon="mdi-cog" @click="openSettings">任务设置</UiButton>
        <span class="truncate text-xs text-muted-foreground"
          >{{ card.model || '沿用会话模型' }} · {{ card.thinkingLevel || '继承' }}</span
        >
      </div>
      <p v-if="card.paths.length || card.retryLimit" class="text-xs text-muted-foreground">
        {{ card.paths.length }} 个路径 · 自动继续 {{ card.retryLimit }} 次
      </p>
    </div>
    <AppDialog
      v-model="open"
      title="任务设置"
      :confirm="readonly ? undefined : { text: '应用', disabled: !valid }"
      @confirm="apply"
    >
      <div class="space-y-4">
        <UiTextarea v-model="paths" label="网关电脑上的文件路径（每行一个）" :readonly="readonly" />
        <UiInput
          v-model.trim="model"
          label="本任务模型 ID"
          :list="listId"
          placeholder="留空沿用会话模型，首次使用起始模型"
          :readonly="readonly"
        />
        <datalist :id="listId">
          <option v-for="item in agent?.models" :key="item.id" :value="item.id">{{ item.name }}</option>
        </datalist>
        <UiInput
          v-model.trim="thinking"
          label="思考等级"
          :list="`${listId}-levels`"
          placeholder="留空沿用智能体设置"
          :readonly="readonly"
        />
        <datalist :id="`${listId}-levels`">
          <option v-for="level in levels" :key="level" :value="level"></option>
        </datalist>
        <div class="grid gap-3 sm:grid-cols-2">
          <UiInput
            v-model.number="limit"
            type="number"
            min="0"
            max="5"
            label="自动继续次数（0–5）"
            :readonly="readonly"
          />
          <UiInput
            v-model.number="seconds"
            type="number"
            min="10"
            max="3600"
            label="间隔秒数（10–3600）"
            :disabled="!limit"
            :readonly="readonly"
          />
        </div>
        <p class="text-xs leading-5 text-muted-foreground">
          设为 0 关闭。只在确认本轮结束且尚未交付时，使用原会话和原模型继续。人工中断后需手动继续。
        </p>
      </div>
    </AppDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onScopeDispose, ref, useId } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import TaskImages from '@/features/agentflow/components/TaskImages.vue'
import type { FlowCardData } from '@/features/agentflow/utils/graph'
import type { InstalledAgent } from '@/types/agent-flow'

const props = defineProps<{ data: FlowCardData; agent?: InstalledAgent; readonly?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean] }>()
const card = computed(() => props.data)
const images = ref<InstanceType<typeof TaskImages>>()
const listId = useId()
const open = ref(false)
const paths = ref('')
const model = ref('')
const thinking = ref('')
const limit = ref(0)
const seconds = ref(30)
const levels = computed(() => {
  const options =
    props.agent?.models.find(item => item.id === model.value)?.thinkingLevels ?? props.agent?.thinkingLevels ?? []
  return [...new Set([...options, 'default'])]
})
const valid = computed(
  () =>
    Number.isInteger(limit.value) &&
    limit.value >= 0 &&
    limit.value <= 5 &&
    (!limit.value || (Number.isInteger(seconds.value) && seconds.value >= 10 && seconds.value <= 3600))
)

function openSettings() {
  paths.value = card.value.paths.join('\n')
  model.value = card.value.model
  thinking.value = card.value.thinkingLevel
  limit.value = card.value.retryLimit
  seconds.value = card.value.retrySeconds
  open.value = true
}

function apply() {
  if (!valid.value || props.readonly) return
  Object.assign(card.value, {
    paths: paths.value
      .split(/\r?\n/)
      .map(path => path.trim())
      .filter(Boolean),
    model: model.value,
    thinkingLevel: thinking.value,
    retryLimit: limit.value,
    retrySeconds: limit.value ? seconds.value : 30
  })
  open.value = false
}

function onPaste(event: ClipboardEvent) {
  const files = Array.from(event.clipboardData?.files ?? [])
  if (!files.length || props.readonly) return
  event.preventDefault()
  void images.value?.add(files)
}

function onDrop(event: DragEvent) {
  if (!props.readonly) void images.value?.add(Array.from(event.dataTransfer?.files ?? []))
}

onScopeDispose(() => emit('busy', false))
</script>
