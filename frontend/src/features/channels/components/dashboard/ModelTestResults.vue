<template>
  <div v-if="!records.length" class="text-xs text-muted-foreground">尚未测试</div>
  <div v-else class="space-y-1 text-xs tabular-nums">
    <section
      v-for="group in groups"
      :key="group.effort"
      :class="detailed ? 'space-y-2 py-2' : 'flex flex-wrap items-center gap-x-1.5 gap-y-0.5'"
    >
      <span v-if="detailed || group.effort || groups.length > 1" class="mr-1 font-medium text-muted-foreground">{{
        group.effort || '默认'
      }}</span>
      <template v-if="detailed">
        <div v-for="test in group.records" :key="test.kind" class="space-y-1 border-l border-border pl-3">
          <p>
            <span :class="tone(test.status)">{{ caption(test) }}</span> · {{ formatDateTimeOr(test.testedAt) }}
          </p>
          <TestTelemetry v-if="test.telemetry" :value="test.telemetry" />
          <p v-if="test.telemetry?.reasoningTokens != null" class="text-muted-foreground">
            思考 {{ test.telemetry.reasoningTokens }} tokens
          </p>
          <FingerprintCandidates
            v-if="test.analysis?.results?.length"
            :candidates="test.analysis.results"
            class="max-w-md"
          />
          <p v-if="test.detail" :class="test.status === 'passed' ? 'text-muted-foreground' : tone(test.status)">
            {{ test.detail }}
          </p>
        </div>
      </template>
      <template v-else>
        <UiTooltip v-for="test in group.checks" :key="test.kind">
          <template #activator>
            <span
              tabindex="0"
              role="img"
              :aria-label="caption(test)"
              class="relative inline-flex size-6 cursor-help items-center justify-center"
              :class="tone(test.status)"
            >
              <UiIcon :icon="icons[test.kind]" :size="18" />
              <UiIcon
                v-if="test.status !== 'passed'"
                :icon="statusIcons[test.status]"
                :size="11"
                class="absolute -right-0.5 bottom-0 rounded-full bg-background"
              />
            </span>
          </template>
          <p>{{ caption(test) }} · {{ formatDateTimeOr(test.testedAt) }}</p>
          <p v-if="test.detail">{{ test.detail }}</p>
        </UiTooltip>
        <UiTooltip v-if="group.sample">
          <template #activator>
            <span
              tabindex="0"
              role="img"
              :aria-label="speedLabel(group.sample)"
              class="inline-flex h-6 cursor-help items-center gap-0.5 whitespace-nowrap font-medium"
              :class="group.sample.telemetry?.tokensPerSecond != null ? 'text-foreground' : 'text-muted-foreground'"
            >
              <UiIcon icon="mdi-lightning-bolt" :size="17" />
              {{
                group.sample.telemetry?.tokensPerSecond != null
                  ? `${group.sample.telemetry.tokensPerSecond.toFixed(1)}/s`
                  : '—'
              }}
              <UiIcon
                v-if="group.speedTest && group.speedTest.status !== 'passed'"
                :icon="statusIcons[group.speedTest.status]"
                :class="tone(group.speedTest.status)"
                :size="13"
              />
            </span>
          </template>
          <p>{{ speedLabel(group.sample) }}</p>
          <p>{{ caption(group.sample) }} · {{ formatDateTimeOr(group.sample.testedAt) }}</p>
          <template v-if="group.sample.telemetry">
            <p>
              首字 {{ seconds(group.sample.telemetry.ttftMs) }} · 总耗时 {{ seconds(group.sample.telemetry.totalMs) }}
            </p>
            <p>{{ speedHint(group.sample.telemetry) }}</p>
          </template>
          <p v-if="group.speedTest && group.speedTest !== group.sample">{{ caption(group.speedTest) }} · 未测得速度</p>
          <p v-if="group.sample.telemetry?.tokensPerSecond == null">可在快捷测试中选择「延迟与速度」</p>
        </UiTooltip>
        <UiTooltip
          v-if="group.fingerprint"
          content-class="max-h-[min(60vh,var(--reka-tooltip-content-available-height))] overflow-y-auto"
        >
          <template #activator>
            <span
              tabindex="0"
              role="img"
              :aria-label="`${caption(group.fingerprint)} ${group.topMatch}`"
              class="inline-flex h-6 max-w-full cursor-help items-center gap-1"
              :class="tone(group.fingerprint.status)"
            >
              <UiIcon icon="mdi-fingerprint" :size="18" />
              <span class="max-w-40 truncate">{{ group.topMatch }}</span>
            </span>
          </template>
          <p>{{ caption(group.fingerprint) }} · {{ formatDateTimeOr(group.fingerprint.testedAt) }}</p>
          <FingerprintCandidates v-if="group.candidates.length" :candidates="group.candidates" />
          <p v-else>{{ group.fingerprint.detail || '暂无候选' }}</p>
        </UiTooltip>
      </template>
    </section>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import type { ModelTestRecord } from '@/types/model-test'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import { seconds, speedHint } from '@/features/channels/utils/testTelemetry'
import FingerprintCandidates from '@/features/channels/components/dashboard/FingerprintCandidates.vue'
import TestTelemetry from '@/features/channels/components/dashboard/TestTelemetry.vue'

const props = defineProps<{ records: ModelTestRecord[]; detailed?: boolean }>()
const labels = {
  vision: '视觉',
  tools: '工具调用',
  thinking: '思考',
  message: '消息',
  speed: '测速',
  reasoning: '糖果推理',
  images: '生图',
  embeddings: '向量',
  decisions: '决策',
  fingerprint: '模型指纹'
}
const icons = {
  vision: 'mdi-eye-outline',
  thinking: 'mdi-brain',
  tools: 'mdi-wrench',
  message: 'mdi-chat-outline',
  reasoning: 'mdi-puzzle-outline',
  images: 'mdi-image',
  embeddings: 'mdi-database',
  decisions: 'mdi-source-branch'
}
const checkOrder = Object.keys(icons)
const statuses = {
  passed: '通过',
  failed: '未通过',
  unverified: '未验证',
  error: '请求失败',
  cancelled: '已停止',
  running: '检测中'
}
const statusIcons = {
  failed: 'mdi-close-circle',
  error: 'mdi-alert-circle',
  unverified: 'mdi-help-circle',
  cancelled: 'mdi-stop-circle',
  running: 'mdi-progress-clock'
}
const tone = (status: ModelTestRecord['status']) =>
  status === 'passed'
    ? 'text-success'
    : status === 'failed' || status === 'error'
      ? 'text-destructive'
      : 'text-muted-foreground'
const caption = (test: ModelTestRecord) =>
  `${labels[test.kind]}：${test.kind === 'fingerprint' && test.status === 'passed' ? '已完成' : statuses[test.status]}`
function speedLabel(test: ModelTestRecord) {
  const speed = test.telemetry?.tokensPerSecond
  return speed == null ? '未测得吐字速度' : `吐字速度 ${speed.toFixed(1)} tokens/s`
}

const groups = computed(() => {
  const grouped = new Map<string, ModelTestRecord[]>()
  for (const record of props.records) {
    const records = grouped.get(record.effort) ?? []
    records.push(record)
    grouped.set(record.effort, records)
  }
  return [...grouped].map(([effort, records]) => {
    records.sort((a, b) => b.testedAt - a.testedAt)
    const checks = records
      .filter((test): test is ModelTestRecord & { kind: keyof typeof icons } => test.kind in icons)
      .sort((a, b) => checkOrder.indexOf(a.kind) - checkOrder.indexOf(b.kind))
    const fingerprint = records.find(test => test.kind === 'fingerprint')
    const candidates = fingerprint?.analysis?.results ?? []
    const topMatch = candidates[0]?.display_name || candidates[0]?.model || ''
    const speedTest = records.find(test => test.kind === 'speed')
    const sample =
      speedTest?.telemetry?.tokensPerSecond != null
        ? speedTest
        : (records.find(test => test.telemetry?.tokensPerSecond != null) ??
          speedTest ??
          records.find(
            test =>
              test.telemetry &&
              (test.kind === 'message' ||
                test.kind === 'thinking' ||
                test.kind === 'reasoning' ||
                test.kind === 'vision')
          ))
    return { effort, records, checks, fingerprint, candidates, topMatch, speedTest, sample }
  })
})
</script>
