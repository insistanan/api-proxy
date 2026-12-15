<template>
  <AppDialog
    :model-value="showLogsDialog"
    :title="`${logsChannel?.name || '渠道'} · ${logsChannel?.kind ?? channelType} 请求日志`"
    :description="channelLogs.length ? `最近 ${channelLogs.length} 次尝试` : undefined"
    size="xl"
    @update:model-value="
      value => {
        if (!value) closeLogsDialog()
      }
    "
  >
    <div v-if="isLoadingLogs" class="flex items-center justify-center py-8">
      <UiSpinner color="primary" />
    </div>
    <UiAlert v-else-if="logsError" type="error">
      {{ logsError }}
      <UiButton v-if="logsChannel" size="small" variant="text" @click="viewer.openLogsDialog(logsChannel)"
        >重新读取</UiButton
      >
    </UiAlert>
    <div v-else class="channel-log-content" :style="statusColors">
      <template v-if="channelLogs.length">
        <dl class="log-summary">
          <div>
            <dt>成功</dt>
            <dd>{{ formatNumber(logSummary.success) }}</dd>
          </div>
          <div>
            <dt>未成功</dt>
            <dd :class="{ 'log-failure-value': logSummary.unfinished > 0 }">
              {{ formatNumber(logSummary.unfinished) }}
            </dd>
          </div>
          <div>
            <dt>重试</dt>
            <dd>{{ formatNumber(logSummary.retried) }}</dd>
          </div>
          <div>
            <dt>P95 耗时</dt>
            <dd>{{ formatDuration(logSummary.p95) }}</dd>
          </div>
        </dl>
        <section class="log-trend-panel">
          <div class="log-trend-header">
            <div class="text-xs text-muted-foreground">最近记录 · 按分钟聚合</div>
            <UiToggleGroup v-model="trendMode" aria-label="趋势指标">
              <UiButton v-for="mode in trendModes" :key="mode.value" :value="mode.value" size="small">{{
                mode.label
              }}</UiButton>
            </UiToggleGroup>
          </div>
          <apexchart type="bar" height="168" :options="logTrendChartOptions" :series="logTrendSeries" />
          <details class="mt-2 text-sm">
            <summary>按分钟查看明细</summary>
            <div class="max-h-64 overflow-auto" tabindex="0">
              <UiTable>
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>指标</th>
                    <th>{{ trendMode === 'duration' ? '耗时' : trendMode === 'traffic' ? '次数' : 'Token' }}</th>
                  </tr>
                </thead>
                <tbody v-for="series in logTrendSeries" :key="series.name">
                  <tr v-for="point in series.data" :key="point.x">
                    <td>{{ formatDateTime(new Date(point.x).toISOString()) }}</td>
                    <td>{{ series.name }}</td>
                    <td>
                      {{
                        point.y === null
                          ? '未记录'
                          : trendMode === 'duration'
                            ? formatDuration(point.y)
                            : formatNumber(point.y)
                      }}
                    </td>
                  </tr>
                </tbody>
              </UiTable>
            </div>
          </details>
        </section>
      </template>

      <div class="log-records-header">
        <span class="text-sm font-medium">最近记录</span>
        <UiButton v-if="logsChannel" :to="allLogsRoute" variant="text" color="primary" size="small"
          >筛选历史日志</UiButton
        >
      </div>

      <div class="channel-logs-table-shell">
        <UiTable class="channel-logs-table">
          <colgroup>
            <col class="log-col-time" />
            <col class="log-col-status" />
            <col class="log-col-model" />
            <col class="log-col-token" />
            <col class="log-col-cache" />
            <col class="log-col-duration" />
            <col class="log-col-detail" />
          </colgroup>
          <thead>
            <tr>
              <th>时间</th>
              <th>状态</th>
              <th>模型</th>
              <th class="log-number-heading">Token<span class="log-heading-note">输入总量 / 输出</span></th>
              <th class="log-number-heading">缓存 Token<span class="log-heading-note">读取 / 写入</span></th>
              <th class="log-number-heading">耗时</th>
              <th class="log-detail-heading">详情</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="channelLogs.length === 0">
              <td colspan="7">
                <EmptyState
                  variant="table"
                  icon="mdi-text-box-search-outline"
                  title="暂无请求日志"
                  description="该渠道目前没有可展示的最近记录。"
                />
              </td>
            </tr>
            <template v-for="log in channelLogs" :key="log.attemptId">
              <tr :class="{ 'log-row-expanded': expandedAttemptId === log.attemptId }">
                <td class="log-time-cell" :title="formatDateTime(log.timestamp)">{{ formatLogTime(log.timestamp) }}</td>
                <td>
                  <span class="log-status" :class="`log-status--${getLogStatusColor(log.status)}`">
                    {{ formatLogStatus(log.status, log.statusCode) }}
                  </span>
                </td>
                <td>
                  <div class="log-model" :title="log.model || '--'">{{ log.model || '--' }}</div>
                  <div class="log-cell-note">
                    {{ log.stream ? '流式' : '非流式' }}<span v-if="log.retried"> · 重试</span>
                  </div>
                </td>
                <td class="log-number-cell">
                  <span class="log-token-pair"
                    ><span>{{ formatTokenCount(logInputTotalTokens(log)) }}</span
                    ><span class="log-pair-divider">/</span><span>{{ formatTokenCount(log.outputTokens) }}</span></span
                  >
                </td>
                <td class="log-number-cell">
                  <span class="log-token-pair"
                    ><span>{{ formatTokenCount(log.cacheReadTokens) }}</span
                    ><span class="log-pair-divider">/</span
                    ><span>{{ formatTokenCount(log.cacheCreationTokens) }}</span></span
                  >
                </td>
                <td class="log-duration-cell">{{ formatDuration(log.durationMs) }}</td>
                <td class="log-detail-cell">
                  <UiButton
                    :icon="expandedAttemptId === log.attemptId ? 'mdi-chevron-up' : 'mdi-chevron-down'"
                    size="x-small"
                    variant="text"
                    :title="log.errorType || log.errorMessage ? '查看错误与连接详情' : '查看连接详情'"
                    :aria-label="`${expandedAttemptId === log.attemptId ? '收起' : '展开'} ${formatLogTime(log.timestamp)} 的请求详情`"
                    :aria-expanded="expandedAttemptId === log.attemptId"
                    :aria-controls="`channel-log-${log.attemptId}`"
                    @click="expandedAttemptId = expandedAttemptId === log.attemptId ? null : log.attemptId"
                  />
                </td>
              </tr>
              <tr
                v-if="expandedAttemptId === log.attemptId"
                :id="`channel-log-${log.attemptId}`"
                class="log-detail-row"
              >
                <td colspan="7">
                  <dl class="log-detail-grid">
                    <div class="log-detail-wide">
                      <dt>上游地址</dt>
                      <dd>{{ log.baseUrl || '未记录' }}</dd>
                    </div>
                    <div>
                      <dt>密钥掩码</dt>
                      <dd>{{ log.keyMask || '未记录' }}</dd>
                    </div>
                    <div>
                      <dt>请求时间</dt>
                      <dd>{{ formatDateTime(log.timestamp) }}</dd>
                    </div>
                    <div>
                      <dt>请求 ID</dt>
                      <dd>{{ log.requestId || '未记录' }}</dd>
                    </div>
                    <div>
                      <dt>尝试 ID</dt>
                      <dd>{{ log.attemptId }}</dd>
                    </div>
                    <div>
                      <dt>输入总量</dt>
                      <dd>
                        {{ formatTokenCount(logInputTotalTokens(log)) }}（未缓存
                        {{ formatTokenCount(log.inputTokens) }}）
                      </dd>
                    </div>
                    <div v-if="(log.cacheCreation5mTokens || 0) + (log.cacheCreation1hTokens || 0) > 0">
                      <dt>缓存写入明细</dt>
                      <dd>
                        5m {{ formatTokenCount(log.cacheCreation5mTokens) }} · 1h
                        {{ formatTokenCount(log.cacheCreation1hTokens) }}
                      </dd>
                    </div>
                    <div v-if="log.errorType || log.errorMessage" class="log-detail-wide log-error-detail">
                      <dt>错误信息</dt>
                      <dd>{{ formatLogError(log) }}</dd>
                    </div>
                  </dl>
                </td>
              </tr>
            </template>
          </tbody>
        </UiTable>
      </div>
    </div>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import { computed, ref, watch } from 'vue'
import { chartColor } from '@/shared/theme'
import { formatDateTime } from '@/shared/utils/datetime'
import { formatDuration, formatNumber, formatTokenCount } from '@/shared/utils/format'
import { defineLazyChart } from '@/shared/utils/lazyChart'
import type { useChannelLogs } from '@/features/channels/composables/useChannelLogs'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'

const apexchart = defineLazyChart(() => import('vue3-apexcharts'))
const props = defineProps<{ viewer: ReturnType<typeof useChannelLogs>; channelType: string }>()
const {
  showLogsDialog,
  logsChannel,
  channelLogs,
  isLoadingLogs,
  logsError,
  trendMode,
  trendModes,
  logSummary,
  logTrendSeries,
  logTrendChartOptions,
  closeLogsDialog,
  formatLogTime,
  getLogStatusColor,
  formatLogStatus,
  formatLogError,
  logInputTotalTokens
} = props.viewer

const expandedAttemptId = ref<string | null>(null)
watch([showLogsDialog, logsChannel], () => {
  expandedAttemptId.value = null
})
const statusColors = {
  '--log-success': chartColor('success'),
  '--log-failure': chartColor('failure')
}

const allLogsRoute = computed(() => ({
  name: 'request-logs',
  query: { type: logsChannel.value?.kind ?? props.channelType, channel: logsChannel.value?.name }
}))
</script>

<style scoped src="@/features/channels/styles/channel-logs.css"></style>
