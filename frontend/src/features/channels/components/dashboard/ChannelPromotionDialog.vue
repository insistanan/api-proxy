<template>
  <AppDialog
    v-model="showPromotionDialog"
    :title="promotionChannel ? '设置促销期 — ' + promotionChannel.name : '设置促销期'"
    size="sm"
    :busy="isSavingPromotion"
    :confirm="{
      text: promotionDuration === 0 && promotionCount === 0 ? '清除促销' : '设置促销',
      color: 'info',
      variant: 'flat',
      loading: isSavingPromotion,
      disabled: isSavingPromotion
    }"
    :cancel-action="closePromotionDialog"
    @confirm="confirmPromotion"
  >
    <!-- 促销渠道在所属分组内临时优先，仍受健康检查与熔断限制。可同时设置时间和成功请求次数，任一限制达到即结束；两项均为 0 时清除促销。 -->
    <UiAlert v-if="promotionError" type="error" class="mb-4">{{ promotionError }}</UiAlert>
    <p v-if="promotionChannel" class="mb-3 text-sm">
      当前{{
        isInPromotion(promotionChannel)
          ? '促销中 · ' + formatPromotionRemaining(promotionChannel.promotionUntil, promotionChannel.promotionCount)
          : '未促销'
      }}。 促销期间在分组内优先调度，时长或成功次数达到上限即结束，两项均填 0 可清除。
    </p>
    <UiAlert
      v-if="promotionChannel?.status === 'suspended' && (promotionDuration || promotionCount)"
      class="mb-3"
      type="warning"
      >设置促销将先恢复该渠道的调度。</UiAlert
    >
    <UiInput
      v-model.number="promotionDuration"
      :disabled="isSavingPromotion"
      label="促销时长（分钟）"
      type="number"
      :min="0"
      density="compact"
      class="mb-3"
    />
    <UiInput
      v-model.number="promotionCount"
      :disabled="isSavingPromotion"
      label="促销请求次数"
      type="number"
      :min="0"
      density="compact"
    />
    <p class="mt-3 text-sm text-muted-foreground">按次数促销仅在本次运行有效，重启后结束。只设置时长则重启后继续。</p>
  </AppDialog>
</template>

<script setup lang="ts">
import { formatPromotionRemaining, isInPromotion } from '@/features/channels/utils/channelMetricsFormat'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
// 促销表单只绑定外部编辑器，避免复制草稿和提交状态。
import type { useChannelPromotion } from '@/features/channels/composables/useChannelPromotion'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'

const props = defineProps<{ editor: ReturnType<typeof useChannelPromotion> }>()
const {
  showPromotionDialog,
  promotionChannel,
  isSavingPromotion,
  promotionError,
  promotionDuration,
  promotionCount,
  closePromotionDialog,
  confirmPromotion
} = props.editor
</script>
