<template>
  <div class="table-frame">
    <UiTable density="compact" class="blocked-logs-table">
      <thead>
        <tr>
          <th class="expand-column"><span class="sr-only">展开状态</span></th>
          <th>时间</th>
          <th>会话 / 请求</th>
          <th>入口</th>
          <th>类型 / 规则</th>
          <th>模型 / 渠道</th>
          <th>命中片段</th>
          <th class="action-column">操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-if="loading">
          <td colspan="8" class="text-center text-muted-foreground py-10">
            <UiSpinner indeterminate size="24" width="2" color="primary" />
          </td>
        </tr>
        <tr v-else-if="groups.length === 0">
          <td colspan="8">
            <EmptyState variant="table" icon="mdi-filter-remove-outline" title="暂无拦截记录" description="调整筛选条件，或等待新的内容安全命中产生记录。" />
          </td>
        </tr>
        <template v-else>
          <template v-for="group in groups" :key="group.key">
            <tr
              class="group-row"
              tabindex="0"
              role="button"
              :aria-expanded="isExpanded(group.key)"
              :aria-label="groupAriaLabel(group, isExpanded(group.key))"
              @click="emit('toggle-group', group.key)"
              @keydown.enter.prevent="emit('toggle-group', group.key)"
              @keydown.space.prevent="emit('toggle-group', group.key)"
            >
              <td class="expand-cell">
                <UiIcon size="20" :icon="isExpanded(group.key) ? 'mdi-chevron-down' : 'mdi-chevron-right'" />
              </td>
              <td class="time-cell">{{ formatTime(group.latestTimestamp) }}</td>
              <td class="identity-cell" :title="group.conversationId || group.latestLog?.requestId || ''">
                <div class="font-medium">{{ groupIdentityLabel(group) }}</div>
                <div class="text-xs text-muted-foreground">
                  {{
                    group.conversationId
                      ? `${group.count} 条记录`
                      : group.latestLog?.requestId || '旧记录无请求 ID'
                  }}
                </div>
              </td>
              <td>
                <div class="chip-list">
                  <UiBadge
                    v-for="value in group.apiTypes || []"
                    :key="value"
                    size="x-small"
                    :color="apiTypeColor(value)"
                    variant="tonal"
                  >
                    {{ apiTypeLabel(value) }}
                  </UiBadge>
                </div>
              </td>
              <td class="type-cell">
                <div class="chip-list">
                  <UiBadge
                    v-for="value in group.blockTypes || []"
                    :key="value"
                    size="x-small"
                    :color="blockTypeColor(value)"
                    variant="tonal"
                  >
                    {{ blockTypeLabel(value) }}
                  </UiBadge>
                </div>
              </td>
              <td class="metadata-cell">
                <div class="font-medium">{{ group.latestLog?.model || '--' }}</div>
                <div class="text-xs text-muted-foreground">{{ group.latestLog?.channelName || '--' }}</div>
              </td>
              <td class="snippet-cell" :title="group.latestLog?.promptSnippet || ''">
                {{ blockedLogSnippetPreview(group.latestLog?.promptSnippet) || '--' }}
              </td>
              <td class="action-cell text-muted-foreground">
                {{ isExpanded(group.key) ? '收起' : '展开' }}
              </td>
            </tr>
            <tr
              v-if="isExpanded(group.key) && (groupDetail(group.key)?.loading || groupDetail(group.key)?.error)"
              class="detail-row detail-state-row"
            >
              <td class="detail-marker"><span aria-hidden="true"></span></td>
              <td colspan="7" class="detail-state-cell">
                <UiSpinner v-if="groupDetail(group.key)?.loading" indeterminate size="18" width="2" />
                <UiAlert
                  v-else-if="groupDetail(group.key)?.error"
                  type="error"
                  variant="text"
                  density="compact"
                  class="mb-0"
                >
                  {{ groupDetail(group.key)?.error }}
                </UiAlert>
              </td>
            </tr>
            <template v-if="isExpanded(group.key) && groupDetail(group.key)">
              <tr
                v-for="{ entry, repeatKey, repeatCount, repeated } in displayedEntries.get(group.key) || []"
                :key="`${group.key}:${entry.id}`"
                class="detail-row"
                :class="{ 'repeat-row': repeated }"
              >
                <td class="detail-marker">
                  <UiButton
                    v-if="repeatCount > 1"
                    :icon="expandedRepeats.has(repeatKey) ? 'mdi-chevron-down' : 'mdi-chevron-right'"
                    variant="text"
                    size="small"
                    :aria-expanded="expandedRepeats.has(repeatKey)"
                    :aria-label="`展开或收起已加载的 ${repeatCount} 条相同脱敏片段`"
                    @click.stop="emit('toggle-repeat', repeatKey)"
                  />
                  <span v-else aria-hidden="true"></span>
                </td>
                <td class="time-cell">{{ formatTime(entry.timestamp) }}</td>
                <td class="request-id-cell" :title="entry.requestId || ''">
                  <div>{{ entry.requestId || '--' }}</div>
                  <div class="text-xs text-muted-foreground">
                    {{ repeatCount > 1 ? `相同片段 · 已加载 ${repeatCount} 条` : '请求 ID' }}
                  </div>
                </td>
                <td>
                  <UiBadge size="x-small" :color="apiTypeColor(entry.apiType)" variant="tonal">
                    {{ apiTypeLabel(entry.apiType) }}
                  </UiBadge>
                </td>
                <td class="type-cell">
                  <UiBadge size="x-small" :color="blockTypeColor(entry.blockType)" variant="tonal">
                    {{ blockTypeLabel(entry.blockType) }}
                  </UiBadge>
                  <UiBadge
                    v-if="parseBlockedLogSnippet(entry.promptSnippet).mode === 'mask'"
                    size="x-small"
                    color="info"
                    variant="tonal"
                    class="ml-1"
                  >已脱敏</UiBadge>
                  <div class="text-xs text-muted-foreground mt-1">{{ ruleLabel(entry.ruleName) }}</div>
                </td>
                <td class="metadata-cell">
                  <div class="font-medium">{{ entry.model || '--' }}</div>
                  <div class="text-xs text-muted-foreground">{{ entry.channelName || '--' }}</div>
                </td>
                <td class="snippet-cell" :title="entry.command || entry.promptSnippet || ''">
                  <span v-if="isDangerousCmdType(entry.blockType) && entry.command" class="command-text">
                    {{ entry.command }}
                  </span>
                  <template v-else>{{ blockedLogSnippetPreview(entry.promptSnippet) || '--' }}</template>
                </td>
                <td class="action-cell">
                  <UiBadge
                    v-if="isDangerousCmdType(entry.blockType) && entry.conversationId && decisionFor(entry)"
                    size="x-small"
                    :color="decisionFor(entry) === 'allow' ? 'success' : 'error'"
                    variant="tonal"
                    class="decision-chip"
                  >
                    {{ decisionFor(entry) === 'allow' ? '已加白' : '已加黑' }}
                  </UiBadge>
                  <UiTooltip v-if="isDangerousCmdType(entry.blockType) && entry.conversationId && entry.commandHash" text="放行本会话的同命令及执行上下文">
                    <template #activator="{ props }">
                      <UiButton
                        v-bind="props"
                        icon="mdi-check-circle-outline"
                        color="success"
                        variant="text"
                        size="small"
                        class="table-action"
                        :aria-label="`移入白名单 ${entry.id}`"
                        :disabled="updatingDecision"
                        @click.stop="emit('apply-decision', entry, 'allow')"
                      />
                    </template>
                  </UiTooltip>
                  <UiTooltip v-if="isDangerousCmdType(entry.blockType) && entry.conversationId && entry.commandHash" text="拦截本会话的同命令及执行上下文">
                    <template #activator="{ props }">
                      <UiButton
                        v-bind="props"
                        icon="mdi-block-helper"
                        color="error"
                        variant="text"
                        size="small"
                        class="table-action"
                        :aria-label="`移入黑名单 ${entry.id}`"
                        :disabled="updatingDecision"
                        @click.stop="emit('apply-decision', entry, 'block')"
                      />
                    </template>
                  </UiTooltip>
                  <UiTooltip
                    v-if="entry.conversationId && decisionFor(entry)"
                    text="解除名单（恢复 AI 审查）"
                  >
                    <template #activator="{ props }">
                      <UiButton
                        v-bind="props"
                        icon="mdi-playlist-remove"
                        variant="text"
                        size="small"
                        class="table-action"
                        :aria-label="`解除名单 ${entry.id}`"
                        :disabled="updatingDecision"
                        @click.stop="emit('remove-decision', entry)"
                      />
                    </template>
                  </UiTooltip>
                  <UiTooltip text="查看详情">
                    <template #activator="{ props }">
                      <UiButton
                        v-bind="props"
                        icon="mdi-open-in-new"
                        variant="text"
                        size="small"
                        class="table-action"
                        :aria-label="`查看记录 ${entry.id}`"
                        @click.stop="emit('open-detail', entry.id)"
                      />
                    </template>
                  </UiTooltip>
                  <UiTooltip text="删除记录">
                    <template #activator="{ props }">
                      <UiButton
                        v-bind="props"
                        icon="mdi-delete"
                        color="error"
                        variant="text"
                        size="small"
                        class="table-action"
                        :aria-label="`删除记录 ${entry.id}`"
                        @click.stop="emit('open-delete', entry)"
                      />
                    </template>
                  </UiTooltip>
                </td>
              </tr>
              <tr v-if="hasMoreEntries(group.key)" class="detail-row detail-more-row">
                <td class="detail-marker"><span aria-hidden="true"></span></td>
                <td colspan="7" class="detail-more-cell">
                  <UiButton
                    variant="tonal"
                    size="small"
                    :loading="groupDetail(group.key)?.loading"
                    @click.stop="emit('load-more', group.key)"
                  >
                    加载更多（{{ loadedCount(group.key) }} / {{ group.count }}）
                  </UiButton>
                </td>
              </tr>
            </template>
          </template>
        </template>
      </tbody>
    </UiTable>
    <slot name="footer"></slot>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import type { BlockedLogEntry, BlockedLogGroup } from '@/types'
import {
  apiTypeColor,
  apiTypeLabel,
  blockTypeColor,
  blockTypeLabel,
  blockedLogSnippetPreview,
  commandDecisionKey,
  formatBlockedLogTime,
  groupAriaLabel,
  groupIdentityLabel,
  isDangerousCmdType,
  parseBlockedLogSnippet,
  ruleLabel,
  type BlockedLogGroupDetailState,
  type DisplayedBlockedLogEntry
} from '@/features/observability/utils/blockedLogPresentation'

const tableProps = defineProps<{
  groups: BlockedLogGroup[]
  loading: boolean
  expandedGroups: Set<string>
  expandedRepeats: Set<string>
  displayedEntries: Map<string, DisplayedBlockedLogEntry[]>
  groupDetails: Map<string, BlockedLogGroupDetailState>
  conversationDecisions: Map<string, 'allow' | 'block'>
  updatingDecision: boolean
}>()
const emit = defineEmits<{
  'toggle-group': [key: string]
  'toggle-repeat': [key: string]
  'load-more': [key: string]
  'open-detail': [id: number]
  'open-delete': [entry: BlockedLogEntry]
  'apply-decision': [entry: BlockedLogEntry, decision: 'allow' | 'block']
  'remove-decision': [entry: BlockedLogEntry]
}>()

const isExpanded = (key: string) => tableProps.expandedGroups.has(key)
const groupDetail = (key: string) => tableProps.groupDetails.get(key)
const loadedCount = (key: string) => tableProps.groupDetails.get(key)?.logs.length || 0
const hasMoreEntries = (key: string) => {
  const detail = tableProps.groupDetails.get(key)
  return Boolean(detail && !detail.loadedAll)
}
const formatTime = (value?: string) => formatBlockedLogTime(value)
const decisionFor = (entry: BlockedLogEntry) =>
  entry.conversationId && entry.commandHash
    ? tableProps.conversationDecisions.get(commandDecisionKey(entry.conversationId, entry.commandHash))
    : undefined
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
