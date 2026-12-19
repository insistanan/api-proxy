<template>
  <UiButton size="small" variant="outlined" prepend-icon="mdi-swap-horizontal" :disabled="disabled" @click="open = true"
    >模板与分享</UiButton
  >
  <AppDialog v-model="open" title="模板与分享" :busy="busy" @update:model-value="reset">
    <div class="space-y-4 text-sm">
      <h4 class="font-semibold">分享当前画布</h4>
      <p class="text-xs leading-5 text-muted-foreground">
        分享码和 JSON 不含图片，ZIP
        包含原图。工作区路径、文件路径列表和运行记录不会导出。分享内容未加密，请检查文字和图片中的隐私信息。
      </p>
      <div class="flex flex-wrap gap-2">
        <UiButton variant="outlined" size="small" :disabled="busy" @click="share('code')">复制分享码</UiButton>
        <UiButton variant="outlined" size="small" :disabled="busy" @click="share('json')">下载 JSON</UiButton>
        <UiButton variant="outlined" size="small" :disabled="busy" @click="share('zip')">打包全部图片（ZIP）</UiButton>
      </div>
      <UiTextarea v-if="exported" readonly :model-value="exported" label="分享码（不含图片）" />
      <hr class="border-border" />
      <h4 class="font-semibold">导入模板</h4>
      <UiTextarea
        v-model="code"
        label="分享码或 JSON"
        placeholder="APXF1.…"
        :disabled="busy"
        @update:model-value="resetSource"
      />
      <div class="flex flex-wrap items-center gap-2">
        <UiButton size="small" :disabled="busy || !code.trim()" @click="inspectCode">预览</UiButton>
        <input
          type="file"
          :disabled="busy"
          accept=".json,.zip"
          aria-label="选择模板文件"
          class="min-w-0 flex-1 text-xs"
          @change="onFile"
        />
      </div>
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <section v-if="preview" class="space-y-2 rounded-control border border-border p-3">
        <h4 class="font-semibold">{{ preview.name }}</h4>
        <p>{{ preview.nodes.length }} 张卡片 · {{ preview.edges.length }} 条连线 · {{ imageCount }} 张图片</p>
        <p v-if="preview.description" class="whitespace-pre-wrap wrap-anywhere">{{ preview.description }}</p>
        <p v-if="unavailable.length" class="text-warning">不可调度：{{ unavailable.join('、') }}</p>
        <p class="text-xs leading-5 text-muted-foreground">
          导入不会启动任务。运行前请检查提示词、模型、自动继续次数和图片，只使用可信来源的模板。
        </p>
        <details v-for="node in preview.nodes.filter(n => n.kind === 'task')" :key="node.id">
          <summary class="cursor-pointer">{{ node.title || '任务' }} · {{ node.model || '沿用会话模型' }}</summary>
          <p class="text-xs text-muted-foreground">
            {{ node.images?.length ?? 0 }} 张图片 ·
            {{ node.retryLimit ? `自动继续 ${node.retryLimit} 次，间隔 ${node.retrySeconds} 秒` : '不自动继续' }}
          </p>
          <p class="whitespace-pre-wrap wrap-anywhere">{{ node.content }}</p>
        </details>
        <p v-if="dirty" class="text-warning">导入会替换尚未保存的画布草稿。</p>
        <UiButton color="primary" size="small" :loading="busy" @click="apply">{{
          dirty ? '放弃草稿并导入' : '导入为新画布'
        }}</UiButton>
      </section>
    </div>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { agentFlowApi } from '@/api/agent-flow'
import { hasFlowGraph } from '@/features/agentflow/utils/graph'
import { apiErrorText } from '@/shared/services/http'
import { useClipboard } from '@/shared/composables/useClipboard'
import { downloadBlob } from '@/shared/utils/download'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import type { AgentFlowInput, InstalledAgent } from '@/types/agent-flow'

const props = defineProps<{
  draft: () => AgentFlowInput
  agents: InstalledAgent[]
  dirty: boolean
  disabled: boolean
}>()
const emit = defineEmits<{ imported: [graph: AgentFlowInput] }>()
const { copyText } = useClipboard()
const open = ref(false)
const busy = ref(false)
const error = ref('')
const code = ref('')
const exported = ref('')
let disposed = false
onScopeDispose(() => {
  disposed = true
})
const source = shallowRef<Blob>()
const preview = shallowRef<AgentFlowInput>()
const imageCount = computed(() => new Set(preview.value?.nodes.flatMap(node => node.images ?? [])).size)
const unavailable = computed(() =>
  Array.from(
    new Set(
      preview.value?.nodes
        .filter(
          node => node.kind === 'agent' && !props.agents.some(agent => agent.managed && agent.id === node.agentId)
        )
        .map(node => node.agentId || '未绑定客户端')
    )
  )
)

function resetSource() {
  error.value = ''
  source.value = undefined
  preview.value = undefined
}
function reset() {
  resetSource()
  code.value = ''
  exported.value = ''
}
async function action(work: () => Promise<void>) {
  busy.value = true
  error.value = ''
  try {
    await work()
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    busy.value = false
  }
}
function share(format: 'code' | 'json' | 'zip') {
  return action(async () => {
    const blob = await agentFlowApi.exportTemplate(props.draft(), format)
    if (disposed) return
    if (format !== 'code') return downloadBlob(`agent-flow.${format}`, blob)
    const text = await blob.text()
    if (disposed) return
    exported.value = text
    await copyText(text, '分享码已复制')
  })
}
function onFile(event: Event) {
  const picker = event.target
  if (!(picker instanceof HTMLInputElement) || !picker.files?.length) return
  code.value = ''
  void inspect(picker.files[0])
  picker.value = ''
}
function inspectCode() {
  void inspect(new Blob([code.value.trim()]))
}
function inspect(blob: Blob) {
  resetSource()
  return action(async () => {
    if (blob.size > 48 * 1024 * 1024) throw new Error('模板包不能超过 48 MiB')
    const graph = await agentFlowApi.importTemplate(blob, false)
    if (disposed) return
    if (!hasFlowGraph(graph)) throw new Error('未收到完整的模板，请重新预览')
    preview.value = graph
    source.value = blob
  })
}
function apply() {
  return action(async () => {
    if (!source.value) return
    const graph = await agentFlowApi.importTemplate(source.value, true)
    if (disposed) return
    if (!hasFlowGraph(graph)) throw new Error('未收到完整的模板，当前草稿未替换')
    emit('imported', graph)
    open.value = false
    reset()
  })
}
</script>
