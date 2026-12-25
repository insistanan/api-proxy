<template>
  <div class="space-y-4">
    <p v-if="error" class="text-sm text-destructive" role="alert">{{ error }}</p>
    <p class="text-sm leading-6 text-muted-foreground">
      每项测试发送一次真实请求，最长等待 90 秒。思考测试默认启用 high，可用上方档位调整；工具测试校验调用格式与参数。
    </p>
    <p v-if="jobs.task.value" role="status" class="text-xs text-muted-foreground">
      {{ running ? '执行中' : '最近任务' }} · {{ jobs.task.value.plan.model }} · 通过
      {{ jobs.task.value.results.filter(result => result.status === 'passed').length }} /
      {{ jobs.task.value.plan.inputs.length }}
    </p>
    <div class="divide-y divide-border border-y border-border">
      <section v-for="item in items" :key="item.kind" class="py-4">
        <div class="flex items-center gap-3">
          <span
            class="flex h-9 w-9 shrink-0 items-center justify-center rounded-control bg-muted"
            :class="statusClass(results[item.kind]?.status)"
          >
            <UiIcon :icon="item.icon" :size="20" />
          </span>
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2 text-sm">
              <span class="font-medium">{{ item.label }}</span><span
                class="text-xs"
                :class="statusClass(results[item.kind]?.status)"
                role="status"
                >{{ statusLabel(results[item.kind]?.status) }}</span
              >
            </div>
            <p class="mt-1 text-xs leading-5 text-muted-foreground">
              {{ results[item.kind]?.detail || item.description }}
            </p>
          </div>
          <UiButton size="small" variant="text" :disabled="jobs.busy.value || !model?.trim()" @click="run([item.kind])"
            >测试</UiButton
          >
        </div>
        <div v-if="results[item.kind]" class="mt-3 space-y-3 pl-12">
          <TestTelemetry
            v-if="results[item.kind]?.telemetry && results[item.kind]?.status !== 'running'"
            :value="results[item.kind]!.telemetry!"
          />
          <details
            v-if="results[item.kind]?.evidence || results[item.kind]?.image"
            class="text-xs text-muted-foreground"
          >
            <summary class="cursor-pointer hover:text-foreground">查看测试内容与返回证据</summary>
            <img
              v-if="results[item.kind]?.image"
              :src="results[item.kind]?.image"
              alt="本次视觉测试图片"
              class="mt-3 h-auto max-w-full rounded-control"
              width="360"
              height="170"
            />
            <pre class="mt-2 max-h-56 overflow-auto whitespace-pre-wrap break-words font-mono leading-6">{{
              results[item.kind]?.evidence
            }}</pre>
          </details>
        </div>
      </section>
    </div>
    <div class="flex flex-wrap items-center justify-between gap-3">
      <p class="text-xs text-muted-foreground">关闭弹窗后继续后台测试，结果自动保存到模型列表。</p>
      <div v-if="running" class="flex items-center gap-2">
        <UiButton variant="outlined" prepend-icon="mdi-stop-circle" @click="stop">停止</UiButton>
        <UiButton variant="tonal" @click="emit('background')">后台运行</UiButton>
      </div>
      <UiButton
        v-else
        color="primary"
        prepend-icon="mdi-test-tube"
        :disabled="jobs.busy.value || !model?.trim()"
        @click="run(items.map(item => item.kind))"
        >测试全部能力</UiButton
      >
    </div>
  </div>
</template>
<script setup lang="ts">
import { errorMessage } from '@/shared/utils/errors'
import { computed, ref, watch } from 'vue'
import type { ApiTab, Channel } from '@/types'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TestTelemetry from '@/features/channels/components/dashboard/TestTelemetry.vue'
import { useQuickTestTask } from '@/features/channels/composables/useQuickTestTask'
import { prepareQuickTestInput } from '@/features/channels/services/quick-tests'
import { createProbeChallenge, type ProbeKind, type ProbeChallenge } from '@/features/channels/services/channel-probe'
import type { QuickTestResult } from '@/types/quick-test'

const props = defineProps<{ channel: Channel; apiType: ApiTab; model: string | null; effort: string }>()
const emit = defineEmits<{
  busy: [value: boolean]
  background: []
  target: [value: { model: string; effort: string }]
}>()
const jobs = useQuickTestTask(
  () => props.channel.id,
  () => props.apiType,
  'capabilities'
)
const running = computed(() => jobs.running.value)
const setupError = ref('')
const error = computed(() => setupError.value || jobs.error.value || jobs.task.value?.error)
const items: Array<{ kind: ProbeKind; label: string; icon: string; description: string }> = [
  {
    kind: 'vision',
    label: '视觉识别',
    icon: 'mdi-eye-outline',
    description: '比较随机图片中两组圆点的数量，校验图片输入与视觉判断。'
  },
  {
    kind: 'tools',
    label: '工具调用',
    icon: 'mdi-wrench',
    description: '要求按随机工单号与优先级调用指定工具，校验结构化参数。'
  },
  {
    kind: 'thinking',
    label: '思考能力',
    icon: 'mdi-brain',
    description: '由乘加结果反推原数，并检查思考内容或思考 token 用量。'
  }
]
type Result = QuickTestResult & { image?: string; evidence: string }
const results = computed(() => {
  const task = jobs.task.value
  const results: Partial<Record<ProbeKind, Result>> = {}
  if (!task || task.plan.model !== props.model?.trim()) return results
  task.results.forEach((result, index) => {
    const input = task.plan.inputs[index]
    if (input?.effort !== (props.effort || (result.kind === 'thinking' ? 'high' : ''))) return
    const probe = input.view as ProbeChallenge | undefined
    results[result.kind as ProbeKind] = {
      ...result,
      image: probe?.kind === 'vision' ? probe.image : undefined,
      evidence: JSON.stringify(
        {
          question: probe?.prompt,
          expected: probe?.expected,
          response: result.text,
          thinking: result.thinking,
          toolCalls: result.calls
        },
        null,
        2
      )
    }
  })
  return results
})
const statusClass = (status?: QuickTestResult['status']) =>
  status === 'passed'
    ? 'text-success'
    : status === 'failed' || status === 'error'
      ? 'text-destructive'
      : status === 'unverified'
        ? 'text-warning'
        : 'text-muted-foreground'
const statusLabel = (status?: QuickTestResult['status']) =>
  status
    ? {
        passed: '已通过',
        failed: '未通过',
        unverified: '未验证',
        error: '请求失败',
        cancelled: '已停止',
        running: '测试中…'
      }[status]
    : '尚未测试'
async function run(kinds: ProbeKind[]) {
  if (jobs.busy.value || !props.model?.trim()) return
  setupError.value = ''
  try {
    const inputs = kinds.map(kind => {
      const probe = createProbeChallenge(kind)
      return prepareQuickTestInput(props.apiType, props.model!.trim(), probe.prompt, {
        kind,
        effort: props.effort || (kind === 'thinking' ? 'high' : ''),
        probe,
        view: probe
      })
    })
    await jobs.start(props.model.trim(), inputs)
  } catch (cause) {
    setupError.value = errorMessage(cause)
  }
}
const stop = jobs.stop
watch(jobs.busy, value => emit('busy', value), { immediate: true })
watch(jobs.task, task => {
  if (task) emit('target', { model: task.plan.model, effort: task.plan.inputs[0]?.effort ?? '' })
})
</script>
