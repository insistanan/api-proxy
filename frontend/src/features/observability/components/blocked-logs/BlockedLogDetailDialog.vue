<template>
  <AppDialog v-model="open" :title="selectedLog && isDangerousCmdType(selectedLog.blockType) ? '命令审批历史' : '内容安全记录'" size="lg">
    <UiBadge v-if="selectedLog" size="small" :color="blockTypeColor(selectedLog.blockType)" variant="tonal" class="mb-3">
      {{ blockTypeLabel(selectedLog.blockType) }}
    </UiBadge>
    <UiProgress v-if="loading" indeterminate color="primary" />
    <dl v-else-if="selectedLog" class="detail-grid">
      <dt>时间</dt>
      <dd>{{ formatBlockedLogTime(selectedLog.timestamp) }}</dd>
      <dt>API 类型</dt>
      <dd>{{ apiTypeLabel(selectedLog.apiType) }}</dd>
      <dt>规则</dt>
      <dd>{{ ruleLabel(selectedLog.ruleName) }}</dd>
      <dt>模型</dt>
      <dd>{{ selectedLog.model || '--' }}</dd>
      <dt>渠道</dt>
      <dd>{{ selectedLog.channelName || '--' }}</dd>
      <dt>会话 ID</dt>
      <dd class="break-text">{{ selectedLog.conversationId || '--' }}</dd>
      <dt>请求 ID</dt>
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
          >查看复核请求与响应</UiButton>
        </dd>
      </template>
      <template v-if="isDangerousCmdType(selectedLog.blockType)">
        <dt>记录状态</dt><dd>历史记录，不能在此重新处理当次请求</dd>
        <dt>命中的命令</dt>
        <dd>
          <pre class="snippet-detail">{{ selectedLog.command || blockedLogSnippetPreview(selectedLog.promptSnippet) || '--' }}</pre>
        </dd>
      </template>
      <dt>命中片段</dt>
      <dd>
        <JsonPreviewTrigger :data="selectedLog.promptSnippet || ''" title="拦截记录内容"><pre class="snippet-detail">{{ selectedLog.promptSnippet || '--' }}</pre></JsonPreviewTrigger>
      </dd>
    </dl>
    <template #actions>
      <UiButton variant="text" @click="open = false">关闭</UiButton>
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import type { BlockedLogEntry } from '@/types'
import {
  apiTypeLabel,
  blockTypeColor,
  blockTypeLabel,
  blockedLogSnippetPreview,
  formatBlockedLogTime,
  isDangerousCmdType,
  ruleLabel
} from '@/features/observability/utils/blockedLogPresentation'

const open = defineModel<boolean>({ required: true })
defineProps<{ selectedLog: BlockedLogEntry | null; loading: boolean }>()
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
