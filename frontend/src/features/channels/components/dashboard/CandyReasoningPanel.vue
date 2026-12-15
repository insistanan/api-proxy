<template>
  <div class="space-y-5">
    <section class="rounded-card border border-border bg-muted/30 p-4" aria-label="题目选择">
      <div class="flex flex-wrap items-center gap-2">
        <UiButton
          v-for="mode in modes"
          :key="mode.value"
          size="small"
          :variant="challengeMode === mode.value ? 'tonal' : 'text'"
          :color="challengeMode === mode.value ? 'primary' : 'default'"
          :prepend-icon="mode.icon"
          :disabled="busy"
          @click="selectMode(mode.value)"
          >{{ mode.label }}</UiButton
        >
        <UiButton
          v-if="challengeMode !== 'original'"
          size="small"
          variant="text"
          prepend-icon="mdi-refresh"
          :disabled="busy"
          @click="regenerate"
          >换一题</UiButton
        >
      </div>
      <p class="mt-3 text-xs leading-5 text-muted-foreground">{{ modeHint }}</p>
    </section>

    <UiAlert v-if="setupError" type="error">
      <span class="min-w-0 break-words leading-6">{{ setupError }}</span>
    </UiAlert>

    <section v-if="challenge" class="space-y-3" aria-label="题目预览">
      <div class="flex flex-wrap items-center gap-2 text-xs">
        <span class="rounded-badge bg-primary/10 px-2.5 py-1 font-medium text-primary">{{
          kindLabel(challenge.kind)
        }}</span>
        <span class="text-muted-foreground">{{ challenge.answerNote }}</span>
      </div>
      <pre
        class="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-card border border-border bg-card p-4 font-mono text-xs leading-6"
        >{{ challenge.prompt }}</pre
      >
    </section>

    <section class="rounded-card border border-border" aria-label="评分结果">
      <header class="flex flex-wrap items-center justify-between gap-3 border-b border-border bg-muted/40 px-4 py-3">
        <span class="flex items-center gap-2 text-sm font-medium"
          ><UiIcon icon="mdi-puzzle-outline" :size="17" />作答与评分</span
        >
        <span v-if="jobs.task.value" role="status" class="break-all text-xs text-muted-foreground">
          {{ running ? '运行中' : jobs.task.value.status === 'cancelled' ? '已停止' : '最近任务' }} ·
          {{ jobs.task.value.plan.model }}
        </span>
        <div class="flex items-center gap-2">
          <UiButton v-if="running" size="small" variant="text" color="warning" @click="stop">停止</UiButton>
          <UiButton v-if="running" size="small" variant="tonal" @click="emit('background')">后台运行</UiButton>
          <UiButton
            size="small"
            color="primary"
            :prepend-icon="running ? 'mdi-loading' : 'mdi-play-circle'"
            :loading="running"
            :disabled="busy || !challenge || !props.model?.trim()"
            @click="run"
            >{{ attempts.length ? '再测一次' : '开始测试' }}</UiButton
          >
        </div>
      </header>
      <div class="p-4">
        <UiAlert v-if="!props.model?.trim()" type="warning">
          <span class="min-w-0 break-words leading-6">请先在上方选择或输入模型。</span>
        </UiAlert>
        <p v-else-if="!attempts.length && !running" class="text-sm text-muted-foreground">
          尚未开始。每次会发送当前题目，并本地验算答案，不把正确答案发给模型。
        </p>
        <div
          v-else-if="running && !currentText"
          class="flex items-center justify-center gap-3 py-6 text-sm text-muted-foreground"
        >
          <UiSpinner size="20" />等待模型回答…
        </div>
        <template v-else-if="currentText && (running || runError)">
          <p v-if="runError" class="mb-2 text-xs text-muted-foreground">以下为未通过完整校验的草稿：</p>
          <pre class="max-h-64 overflow-auto whitespace-pre-wrap break-words text-xs leading-6">{{ currentText }}</pre>
        </template>
        <UiAlert v-if="runError" type="error">
          <span class="min-w-0 whitespace-pre-wrap break-words leading-6">{{ runError }}</span>
        </UiAlert>
      </div>
    </section>

    <UiAlert v-if="comparison && challengeMode !== 'original'" :type="comparison.same ? 'warning' : 'info'">
      <span class="min-w-0 break-words leading-6">
        同数据对照：变题答 {{ comparison.variant ?? '未识别' }}，对照答 {{ comparison.control ?? '未识别' }}。
        {{
          comparison.same
            ? '两个问法答成同一个数，模型可能没有按题面变化重新推理。'
            : '两个问法答案不同，至少说明模型没有直接复用同一个数字；对错仍需看上面的评分。'
        }}
      </span>
    </UiAlert>

    <section v-if="attempts.length" class="space-y-3" aria-label="历史作答">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h3 class="text-sm font-semibold">{{ kindLabel(challenge?.kind ?? 'variant') }}作答记录</h3>
        <span class="text-xs tabular-nums text-muted-foreground">{{ correctCount }}/{{ attempts.length }} 次答对</span>
      </div>
      <ol class="space-y-2">
        <li v-for="attempt in attempts" :key="attempt.id" class="overflow-hidden rounded-card border border-border">
          <div class="flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-3">
            <span
              class="flex size-7 shrink-0 items-center justify-center rounded-control text-xs font-semibold"
              :class="attempt.correct ? 'bg-success/10 text-success' : 'bg-destructive/10 text-destructive'"
            >
              <UiIcon :icon="attempt.correct ? 'mdi-check' : 'mdi-close'" :size="16" />
            </span>
            <span class="text-sm font-medium" :class="attempt.correct ? 'text-success' : 'text-destructive'">{{
              attempt.correct ? '答对' : '答错'
            }}</span>
            <span class="text-xs text-muted-foreground"
              >模型答 {{ attempt.extracted ?? '未识别到答案标记' }} · 参考答案 {{ attempt.answer ?? '—' }}</span
            >
            <span class="ml-auto text-xs tabular-nums text-muted-foreground">{{
              attempt.durationMs ? `${(attempt.durationMs / 1000).toFixed(1)}s` : ''
            }}</span>
          </div>
          <details class="group border-t border-border/70">
            <summary
              class="flex cursor-pointer list-none items-center justify-between gap-3 px-3.5 py-2 text-xs text-muted-foreground transition-colors hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-ring"
            >
              查看原始回答<UiIcon
                icon="mdi-chevron-down"
                :size="15"
                class="shrink-0 transition-transform group-open:rotate-180"
              />
            </summary>
            <pre
              class="max-h-64 overflow-auto whitespace-pre-wrap break-words border-t border-border/70 bg-muted/20 p-3.5 font-mono text-xs leading-6"
              >{{ attempt.text }}</pre
            >
          </details>
        </li>
      </ol>
    </section>
  </div>
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Channel } from '@/types'
import { useQuickTestTask } from '@/features/channels/composables/useQuickTestTask'
import { prepareQuickTestInput } from '@/features/channels/services/quick-tests'
import type { ApiTab } from '@/features/channels/services/channel-api'
import {
  generatePair,
  gradeChallenge,
  originalChallenge,
  type CandyChallenge
} from '@/features/channels/utils/candyReasoning'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'

type Mode = 'original' | 'variant' | 'control'
interface Attempt {
  id: string
  text: string
  extracted: number | null
  answer: number | null
  correct: boolean
  durationMs: number
  kind: CandyChallenge['kind']
}

const props = defineProps<{ channel: Channel; apiType: ApiTab; model: string | null; effort: string }>()
const emit = defineEmits<{
  busy: [value: boolean]
  background: []
  target: [value: { model: string; effort: string }]
}>()
const jobs = useQuickTestTask(
  () => props.channel.id,
  () => props.apiType,
  'reasoning'
)

const modes: Array<{ value: Mode; label: string; icon: string }> = [
  { value: 'original', label: '原题校准', icon: 'mdi-test-tube' },
  { value: 'variant', label: '随机变题', icon: 'mdi-dice-6' },
  { value: 'control', label: '同数据对照', icon: 'mdi-swap-horizontal' }
]
const challengeMode = ref<Mode>('variant')
const challenge = ref<CandyChallenge | null>(null)
// 变题与对照必须共用同一组数量；换题时成对替换。
const pair = ref<{ variant: CandyChallenge; control: CandyChallenge } | null>(null)
const attemptsByMode = ref<Record<Mode, Attempt[]>>({ original: [], variant: [], control: [] })
const running = computed(() => jobs.running.value)
const currentText = ref('')
const runError = computed(
  () =>
    jobs.error.value ||
    jobs.task.value?.error ||
    jobs.task.value?.results.find(result => result.status === 'error')?.detail ||
    ''
)
const setupError = ref('')

const attempts = computed(() => attemptsByMode.value[challengeMode.value])
const busy = computed(() => jobs.busy.value)
const correctCount = computed(() => attempts.value.filter(attempt => attempt.correct).length)
const modeHint = computed(
  () =>
    ({
      original: '固定原题，用来确认模型能读懂“形状可凭手感分辨”这一条件。参考答案 21。',
      variant: '随机生成同结构的新题，数量、名称和表格顺序都会变化；答案由本地验算，不随题面泄露给模型。',
      control: '直接复用“随机变题”当前这道题的数量，只禁止按形状挑选。先各测一次，就能对照两种问法。'
    })[challengeMode.value]
)
// 两种问法都至少作答一次后，直接比较最近一次答案是否雷同。
const comparison = computed(() => {
  const variant = attemptsByMode.value.variant[0]
  const control = attemptsByMode.value.control[0]
  if (!variant || !control) return null
  return {
    variant: variant.extracted,
    control: control.extracted,
    same: variant.extracted !== null && variant.extracted === control.extracted
  }
})

function kindLabel(kind: CandyChallenge['kind']) {
  return { calibration: '原题', variant: '随机变题', control: '同数据对照' }[kind]
}

function newPair(): { variant: CandyChallenge; control: CandyChallenge } {
  return generatePair()
}

function show(mode: Mode) {
  challengeMode.value = mode
  setupError.value = ''
  try {
    if (mode === 'original') {
      challenge.value = originalChallenge()
      return
    }
    pair.value ??= newPair()
    challenge.value = pair.value[mode === 'control' ? 'control' : 'variant']
  } catch (error) {
    challenge.value = null
    setupError.value = error instanceof Error ? error.message : String(error)
  }
}

function selectMode(mode: Mode) {
  show(mode)
}

// 换题只影响变题与对照，两者一起更新并清空这两组作答，避免拿旧答案对照新题。
function regenerate() {
  if (busy.value) return
  try {
    pair.value = newPair()
    attemptsByMode.value = { ...attemptsByMode.value, variant: [], control: [] }
    show(challengeMode.value)
  } catch (error) {
    challenge.value = null
    setupError.value = error instanceof Error ? error.message : String(error)
  }
}

async function run() {
  if (busy.value || !challenge.value || !props.model?.trim()) return
  const target = challenge.value
  try {
    const input = prepareQuickTestInput(props.apiType, props.model.trim(), target.prompt, {
      kind: 'reasoning',
      effort: props.effort,
      expected: target.answer,
      view: { challenge: target, mode: challengeMode.value, pair: pair.value, attempts: attemptsByMode.value }
    })
    await jobs.start(props.model.trim(), [input])
  } catch (cause) {
    setupError.value = cause instanceof Error ? cause.message : String(cause)
  }
}
const stop = jobs.stop
let restoredTaskId = ''
let gradedTaskId = ''
watch(jobs.busy, value => emit('busy', value), { immediate: true })
watch(jobs.task, task => {
  if (!task) return
  const input = task.plan.inputs[0]
  const view = input?.view as
    | { challenge: CandyChallenge; mode: Mode; pair: typeof pair.value; attempts: typeof attemptsByMode.value }
    | undefined
  if (!view) return
  if (restoredTaskId !== task.id) {
    restoredTaskId = task.id
    challenge.value = view.challenge
    challengeMode.value = view.mode
    pair.value = view.pair
    attemptsByMode.value = view.attempts
    emit('target', { model: task.plan.model, effort: input.effort })
  }
  const result = task.results[0]
  currentText.value = result?.text ?? ''
  if (!result || !['passed', 'failed', 'unverified'].includes(result.status) || gradedTaskId === task.id) return
  gradedTaskId = task.id
  const grade = gradeChallenge(view.challenge, result.text)
  attemptsByMode.value = {
    ...attemptsByMode.value,
    [view.mode]: [
      {
        id: task.id,
        text: result.text,
        extracted: grade.extracted,
        answer: view.challenge.answer,
        correct: grade.correct,
        durationMs: result.telemetry?.totalMs ?? 0,
        kind: view.challenge.kind
      },
      ...attemptsByMode.value[view.mode]
    ].slice(0, 20)
  }
})

show('variant')
</script>
