<template>
  <div class="space-y-4">
    <p class="text-sm leading-6 text-muted-foreground">每项测试发送一次真实请求，最长等待 90 秒。思考测试默认启用 high，可用上方档位调整；工具测试校验调用格式与参数。</p>
    <div class="divide-y divide-border border-y border-border">
      <section v-for="item in items" :key="item.kind" class="py-4">
        <div class="flex items-center gap-3">
          <span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-control bg-muted" :class="statusClass(results[item.kind]?.status)">
            <UiIcon :icon="item.icon" :size="20" />
          </span>
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2 text-sm"><span class="font-medium">{{ item.label }}</span><span class="text-xs" :class="statusClass(results[item.kind]?.status)" role="status">{{ running === item.kind ? '测试中…' : statusLabel(results[item.kind]?.status) }}</span></div>
            <p class="mt-1 text-xs leading-5 text-muted-foreground">{{ results[item.kind]?.detail || item.description }}</p>
          </div>
          <UiButton size="small" variant="text" :disabled="!!running || !model?.trim()" @click="run([item.kind])">测试</UiButton>
        </div>
        <div v-if="results[item.kind]" class="mt-3 space-y-3 pl-12">
          <TestTelemetry v-if="results[item.kind]?.telemetry" :value="results[item.kind]!.telemetry!" />
          <details v-if="results[item.kind]?.evidence || results[item.kind]?.image" class="text-xs text-muted-foreground">
            <summary class="cursor-pointer hover:text-foreground">查看测试内容与返回证据</summary>
            <img v-if="results[item.kind]?.image" :src="results[item.kind]?.image" alt="本次视觉测试图片" class="mt-3 h-auto max-w-full rounded-control" width="360" height="170" />
            <pre class="mt-2 max-h-56 overflow-auto whitespace-pre-wrap break-words font-mono leading-6">{{ results[item.kind]?.evidence }}</pre>
          </details>
        </div>
      </section>
    </div>
    <div class="flex items-center justify-between gap-3">
      <p class="text-xs text-muted-foreground">结果仅对应当前渠道、协议、模型与思考档位。</p>
      <UiButton v-if="running" variant="outlined" prepend-icon="mdi-stop-circle" @click="stop">停止</UiButton>
      <UiButton v-else color="primary" prepend-icon="mdi-test-tube" :disabled="!model?.trim()" @click="run(items.map(item => item.kind))">测试全部能力</UiButton>
    </div>
  </div>
</template>
<script setup lang="ts">
import { ref, watch, onUnmounted } from 'vue'
import type { ApiTab, Channel } from '@/types'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TestTelemetry from '@/features/channels/components/dashboard/TestTelemetry.vue'
import { testChannelWithModel } from '@/features/channels/services/channel-test'
import { createProbeChallenge, type ProbeKind, type ProbeVerdict, type TestTelemetry as Telemetry } from '@/features/channels/services/channel-probe'

const props = defineProps<{ channel: Channel; apiType: ApiTab; model: string | null; effort: string }>()
const emit = defineEmits<{ busy: [value: boolean] }>()
type Result = { status: ProbeVerdict['status'] | 'error' | 'cancelled'; detail: string; telemetry?: Telemetry; evidence?: string; image?: string }
const items: Array<{ kind: ProbeKind; label: string; icon: string; description: string }> = [
  { kind: 'vision', label: '视觉识别', icon: 'mdi-eye-outline', description: '比较随机图片中两组圆点的数量，校验图片输入与视觉判断。' },
  { kind: 'tools', label: '工具调用', icon: 'mdi-wrench', description: '要求按随机工单号与优先级调用指定工具，校验结构化参数。' },
  { kind: 'thinking', label: '思考能力', icon: 'mdi-brain', description: '由乘加结果反推原数，并检查思考内容或思考 token 用量。' }
]
const results = ref<Partial<Record<ProbeKind, Result>>>({})
const running = ref<ProbeKind | null>(null)
let controller: AbortController | undefined
let revision = 0
const statusClass = (status?: Result['status']) => status === 'passed' ? 'text-success' : status === 'failed' || status === 'error' ? 'text-destructive' : status === 'unverified' ? 'text-warning' : 'text-muted-foreground'
const statusLabel = (status?: Result['status']) => status ? { passed: '已通过', failed: '未通过', unverified: '未验证', error: '请求失败', cancelled: '已停止' }[status] : '尚未测试'

async function run(kinds: ProbeKind[]) {
  if (running.value || !props.channel.id || !props.model?.trim()) return
  const request = new AbortController()
  const current = ++revision
  controller = request
  emit('busy', true)
  try {
    for (const kind of kinds) {
      if (request.signal.aborted || current !== revision) break
      running.value = kind
      results.value[kind] = undefined
      let text = ''
      let telemetry: Telemetry | undefined
      const signal = AbortSignal.any([request.signal, AbortSignal.timeout(90_000)])
      try {
        const probe = createProbeChallenge(kind)
        const image = probe.kind === 'vision' ? probe.image : undefined
        results.value[kind] = { status: 'unverified', detail: '等待模型返回…', image }
        await testChannelWithModel(props.apiType, props.channel.id, props.model, probe.prompt, chunk => { text += chunk }, {
          channelIndex: props.channel.index,
          thinking: props.effort || (kind === 'thinking' ? 'high' : ''),
          signal,
          probe,
          onTelemetry: value => { telemetry = value },
          onProbeResult: (verdict, evidence) => {
            if (current !== revision) return
            results.value[kind] = {
              ...verdict, telemetry, image,
              evidence: JSON.stringify({ question: probe.prompt, expected: probe.expected, response: evidence.text, thinking: evidence.thinking, reasoningTokens: evidence.reasoningTokens, toolCalls: evidence.calls }, null, 2)
            }
          }
        })
      } catch (error) {
        if (current !== revision) break
        results.value[kind] = {
          ...results.value[kind], status: request.signal.aborted ? 'cancelled' : 'error',
          detail: request.signal.aborted ? '测试已停止，未完成验证。' : signal.aborted ? '测试超过 90 秒，未完成验证。' : error instanceof Error ? error.message : String(error),
          evidence: text, telemetry
        }
      }
    }
  } finally {
    running.value = null
    controller = undefined
    emit('busy', false)
  }
}
function stop() { controller?.abort() }
watch(() => [props.channel.id, props.apiType, props.model, props.effort], () => { revision++; stop(); results.value = {} })
onUnmounted(() => { revision++; stop() })
</script>
