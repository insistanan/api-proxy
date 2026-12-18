<template>
  <AppDialog
    v-model="open"
    :title="conversation ? `对话详情 · ${displayConversationName(conversation)}` : '对话详情'"
    size="xl"
  >
    <!-- ID & Meta -->
    <div class="conversation-detail-content">
      <div class="flex flex-wrap items-center justify-between mb-4 gap-2">
        <div class="flex items-center gap-2">
          <div>
            <div class="text-xs text-muted-foreground">内部对话 ID</div>
            <span class="text-base font-medium font-bold font-mono conversation-detail-id">{{ conversation?.id }}</span>
          </div>
          <UiButton
            icon="mdi-content-copy"
            size="x-small"
            variant="text"
            color="primary"
            title="复制ID"
            @click="emit('copy-text', conversation?.id || '')"
          />
        </div>
        <div class="flex items-center gap-2">
          <UiBadge size="small" color="primary" variant="tonal" class="uppercase">{{ conversation?.apiKind }}</UiBadge>
          <UiBadge
            v-if="conversation?.isSending"
            size="small"
            color="success"
            variant="tonal"
            prepend-icon="mdi-loading"
            class="sending-chip"
          >
            <template v-if="(conversation?.activeRequests || 0) > 1"
              >{{ conversation?.activeRequests }} 个请求进行中</template
            >
            <template v-else>请求进行中</template>
          </UiBadge>
          <UiBadge v-else size="small" color="grey" variant="tonal">已完成/空闲</UiBadge>
        </div>
      </div>

      <form class="flex items-start flex-wrap gap-2 mb-4" @submit.prevent="emit('save-name')">
        <UiInput
          v-model="detailName"
          label="对话名称"
          placeholder="为对话命名"
          maxlength="120"
          counter="120"
          density="compact"
          :disabled="savingName"
        />
        <UiButton
          type="submit"
          color="primary"
          :loading="savingName"
          :disabled="!detailName.trim() || detailName.trim() === (conversation?.name || '')"
          >保存名称</UiButton
        >
        <UiButton variant="tonal" prepend-icon="mdi-history" @click="emit('open-trace')">查看上下文与轨迹</UiButton>
      </form>

      <!-- Grid Info -->
      <div class="grid grid-cols-12 gap-2 mb-2">
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <div class="info-card">
            <span class="info-label">请求模型</span>
            <span class="info-value font-mono">{{ conversation?.lastModel || '--' }}</span>
          </div>
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <div class="info-card">
            <span class="info-label">实际路由模型</span>
            <span class="info-value font-mono">{{ conversation?.lastResolvedModel || '--' }}</span>
          </div>
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <div class="info-card">
            <span class="info-label">首次看到时间</span>
            <span class="info-value text-xs">{{
              conversation?.firstSeenAt ? formatConversationDateTime(conversation.firstSeenAt) : '--'
            }}</span>
          </div>
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <div class="info-card">
            <span class="info-label">最近活动时间</span>
            <span class="info-value text-xs">{{
              conversation?.lastSeenAt ? formatConversationDateTime(conversation.lastSeenAt) : '--'
            }}</span>
          </div>
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-4">
          <div class="info-card text-center">
            <span class="info-label">总请求次数</span>
            <span class="info-value text-lg text-primary">{{ conversation?.requestCount || 0 }}</span>
          </div>
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-4">
          <div class="info-card text-center">
            <span class="info-label">总错误次数</span>
            <span class="info-value text-lg text-destructive">{{ conversation?.errorCount || 0 }}</span>
          </div>
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-4">
          <div class="info-card text-center">
            <span class="info-label">固定渠道</span>
            <span class="info-value text-sm">
              <span v-if="conversation?.routeOverride"> #{{ conversation.routeOverride.channelIndex }} </span>
              <span v-else class="text-muted-foreground">默认调度</span>
            </span>
          </div>
        </div>
        <div v-if="conversation?.clientFamily || conversation?.identitySource" class="min-w-0 col-span-12">
          <div class="info-card info-card--horizontal">
            <span class="info-label">客户端身份</span>
            <span class="info-value font-mono">
              {{ conversation?.clientFamily || '未知客户端' }}
              <span v-if="conversation?.identitySource" class="text-muted-foreground">
                · {{ conversation.identitySource }}</span
              >
            </span>
          </div>
        </div>
      </div>

      <div class="mt-4">
        <div class="text-sm font-medium font-bold mb-2 flex items-center gap-2">
          <span class="prompt-section-marker" aria-hidden="true"></span>
          <span>图片指纹（{{ conversation?.imageFingerprints?.length || 0 }}）</span>
        </div>
        <div v-if="!conversation?.imageFingerprints?.length" class="text-xs text-muted-foreground">
          该对话尚未收到图片。
        </div>
        <div v-else class="image-fingerprint-list">
          <div v-for="fingerprint in conversation.imageFingerprints" :key="fingerprint" class="image-fingerprint-item">
            <span class="font-mono">{{ fingerprint }}</span>
            <UiButton
              size="x-small"
              icon="mdi-content-copy"
              variant="text"
              color="primary"
              title="复制图片指纹"
              @click="emit('copy-text', fingerprint)"
            />
          </div>
        </div>
      </div>

      <!-- 错误信息 (如果有) -->
      <UiAlert
        v-if="conversation?.lastError"
        type="error"
        icon="mdi-alert-circle"
        title="最近一次请求报错"
        class="mb-4 text-xs border-error border"
      >
        <div class="flex items-start justify-between mt-1">
          <pre class="error-pre">{{ conversation.lastError }}</pre>
          <UiButton
            size="x-small"
            icon="mdi-content-copy"
            variant="text"
            color="error"
            title="复制报错"
            @click="emit('copy-text', conversation.lastError || '')"
          />
        </div>
      </UiAlert>

      <CommandSafetyHistory v-if="open && conversation" :conversation-id="conversation.id" />

      <!-- 提示词详情 -->
      <div class="mt-4">
        <div class="text-sm font-medium font-bold mb-3 flex items-center gap-2">
          <span class="prompt-section-marker" aria-hidden="true"></span>
          <span>对话提示词历史</span>
        </div>
        <!-- 保存该会话前 3 条不同的真实用户输入；展示与复制均使用完整原文 -->

        <!-- 无提示词 -->
        <div
          v-if="!conversation || normalizeConversationPrompts(conversation).length === 0"
          class="prompt-empty text-center py-4 rounded text-muted-foreground text-sm"
        >
          暂无提示词记录
        </div>

        <!-- 提示词卡片列表 -->
        <div v-else class="flex flex-col gap-3">
          <div
            v-for="(prompt, idx) in normalizeConversationPrompts(conversation)"
            :key="idx"
            class="prompt-detail-card"
          >
            <div class="prompt-card-header">
              <UiBadge size="x-small" color="primary" variant="flat" class="font-bold"> 输入 #{{ idx + 1 }} </UiBadge>
              <span class="flex-1"></span>
              <span class="prompt-length text-xs text-muted-foreground">{{ formatNumber(prompt.length) }} 字符</span>
              <UiButton
                size="x-small"
                variant="text"
                icon="mdi-content-copy"
                color="primary"
                title="复制提示词"
                @click="emit('copy-text', prompt)"
              />
            </div>
            <div class="prompt-card-body">
              {{ prompt }}
            </div>
          </div>
        </div>
      </div>
    </div>
    <template #actions>
      <UiButton
        v-if="conversation"
        color="error"
        variant="tonal"
        prepend-icon="mdi-delete"
        @click="emit('delete', conversation)"
      >
        删除对话
      </UiButton>
      <span class="flex-1"></span>
      <UiButton color="primary" variant="tonal" prepend-icon="mdi-swap-horizontal" @click="emit('open-route')">
        去固定该会话渠道
      </UiButton>
      <UiButton variant="outlined" @click="open = false">关闭</UiButton>
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import CommandSafetyHistory from '@/features/observability/components/conversation/CommandSafetyHistory.vue'
import type { ConversationEntry } from '@/types'
import {
  normalizeConversationPrompts,
  displayConversationName,
  formatConversationDateTime
} from '@/features/observability/utils/conversationPresentation'
import { formatNumber } from '@/shared/utils/format'

const open = defineModel<boolean>({ required: true })
const detailName = defineModel<string>('detailName', { required: true })
defineProps<{ conversation: ConversationEntry | null; savingName: boolean }>()
const emit = defineEmits<{
  'save-name': []
  'open-trace': []
  'open-route': []
  delete: [item: ConversationEntry]
  'copy-text': [text: string]
}>()
</script>
