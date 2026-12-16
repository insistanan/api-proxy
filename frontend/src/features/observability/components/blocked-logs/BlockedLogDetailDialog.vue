<template>
  <AppDialog
    v-model="open"
    :title="selectedLog && isDangerousCmdType(selectedLog.blockType) ? '命令审批历史' : '内容安全记录'"
    size="lg"
  >
    <UiBadge
      v-if="selectedLog"
      size="small"
      :color="blockTypeColor(selectedLog.blockType)"
      variant="tonal"
      class="mb-3"
    >
      {{ blockTypeLabel(selectedLog.blockType) }}
    </UiBadge>
    <UiProgress v-if="loading" indeterminate color="primary" />
    <dl v-else-if="selectedLog" class="detail-grid">
      <template v-if="selectedLog.hitCount > 1">
        <dt>累计命中</dt>
        <dd>{{ selectedLog.hitCount }} 次</dd>
      </template>
      <dt>最近命中</dt>
      <dd>{{ formatBlockedLogTime(selectedLog.timestamp) }}</dd>
      <dt>API 类型</dt>
      <dd>{{ apiTypeLabel(selectedLog.apiType) }}</dd>
      <dt>规则</dt>
      <dd>{{ ruleLabel(selectedLog.ruleName) }}</dd>
      <template v-if="disposition || revealedSecrets.length || snippet.path">
        <template v-if="disposition">
          <dt>处置结果</dt>
          <dd>{{ disposition }}</dd>
        </template>
        <template v-if="snippet.mode === 'mask' && !selectedLog.canReveal">
          <dt>{{ revealFieldLabel }}</dt>
          <dd>此记录未关联原文</dd>
        </template>
        <template v-if="revealedSecrets.length">
          <dt>{{ revealFieldLabel }}</dt>
          <dd>
            <BlockedLogSecretList :items="revealedSecrets" />
          </dd>
        </template>
        <template v-if="snippet.path">
          <dt>内容来源</dt>
          <dd>{{ snippet.source }}</dd>
          <dt>命中位置</dt>
          <dd class="break-text">
            <code>{{ snippet.path }}</code>
          </dd>
        </template>
      </template>
      <dt>模型</dt>
      <dd>{{ selectedLog.model || '--' }}</dd>
      <dt>渠道</dt>
      <dd>{{ selectedLog.channelName || '--' }}</dd>
      <dt>会话 ID</dt>
      <dd class="break-text">{{ selectedLog.conversationId || '--' }}</dd>
      <dt>{{ selectedLog.hitCount > 1 ? '最近请求 ID' : '请求 ID' }}</dt>
      <dd class="break-text">{{ selectedLog.requestId || '--' }}</dd>
      <template v-if="selectedLog.aiReview">
        <dt>AI 复核模型</dt>
        <dd>{{ selectedLog.aiReview.model || '--' }}</dd>
        <dt>AI 复核渠道</dt>
        <dd>{{ selectedLog.aiReview.channelName || '--' }}</dd>
        <dt>AI 复核原因</dt>
        <dd class="break-text">{{ selectedLog.aiReview.reason }}</dd>
        <dt>AI 复核来源</dt>
        <dd>{{ selectedLog.aiReview.reused ? '复用同会话结论' : '本次复核' }}</dd>
        <dt>AI 复核日志</dt>
        <dd>
          <UiButton
            v-if="selectedLog.aiReview.requestId"
            size="small"
            variant="tonal"
            :to="{ path: '/logs', query: { tab: 'system', id: selectedLog.aiReview.requestId } }"
            >查看复核请求与响应</UiButton
          >
        </dd>
      </template>
      <template v-if="isDangerousCmdType(selectedLog.blockType)">
        <dt>记录状态</dt>
        <dd>历史记录，不能在此重新处理当次请求</dd>
        <dt>命中的命令</dt>
        <dd>
          <pre class="snippet-detail">{{
            selectedLog.command || blockedLogSnippetPreview(selectedLog.promptSnippet) || '--'
          }}</pre>
        </dd>
      </template>
      <template v-if="revealError">
        <dt>原文</dt>
        <dd class="text-error">{{ revealError }}</dd>
      </template>
      <dt>命中片段</dt>
      <dd>
        <JsonPreviewTrigger :data="selectedLog.promptSnippet || ''" title="拦截记录内容">
          <pre class="snippet-detail">{{ selectedLog.promptSnippet || '--' }}</pre>
        </JsonPreviewTrigger>
      </dd>
    </dl>
    <template #actions>
      <UiButton v-if="selectedLog?.canReveal" variant="tonal" color="primary" :loading="revealing" @click="reveal">{{
        revealActionLabel
      }}</UiButton>
      <UiButton variant="text" @click="open = false">关闭</UiButton>
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import BlockedLogSecretList from '@/features/observability/components/blocked-logs/BlockedLogSecretList.vue'
import type { BlockedLogEntry, BlockedLogSecret } from '@/types'
import { observabilityApi } from '@/api/observability'
import {
  apiTypeLabel,
  blockTypeColor,
  blockTypeLabel,
  blockedLogSnippetPreview,
  formatBlockedLogTime,
  isDangerousCmdType,
  parseBlockedLogSnippet,
  revealSecretActionLabel,
  revealSecretFieldLabel,
  ruleLabel
} from '@/features/observability/utils/blockedLogPresentation'

const open = defineModel<boolean>({ required: true })
const props = defineProps<{ selectedLog: BlockedLogEntry | null; loading: boolean }>()
const snippet = computed(() => parseBlockedLogSnippet(props.selectedLog?.promptSnippet))
const dispositionLabels: Record<string, string> = { block: '已阻断', mask: '已脱敏', audit: '仅审计' }
const disposition = computed(() => dispositionLabels[snippet.value.mode])
const revealActionLabel = computed(() => revealSecretActionLabel(snippet.value.mode))
const revealFieldLabel = computed(() => revealSecretFieldLabel(snippet.value.mode))
const revealedSecrets = ref<BlockedLogSecret[]>([])
const revealing = ref(false)
const revealError = ref('')

watch([open, () => props.selectedLog?.id], () => {
  revealedSecrets.value = []
  revealError.value = ''
})

const reveal = async () => {
  const id = props.selectedLog?.id
  if (!id) return
  revealing.value = true
  revealError.value = ''
  try {
    const response = await observabilityApi.revealBlockedLogSecrets(id)
    if (!open.value || id !== props.selectedLog?.id) return
    revealedSecrets.value = response.secrets
    if (!revealedSecrets.value.length) revealError.value = '这条记录没有可查看的原文'
  } catch (error) {
    revealError.value = error instanceof Error ? error.message : '查看原文失败'
  } finally {
    revealing.value = false
  }
}
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
