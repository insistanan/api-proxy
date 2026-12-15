<template>
  <AppDialog
    v-model="batchDialog"
    :busy="batchStarting"
    :title="batchNames ? `批量翻译选中的 ${batchNames.length} 个技能` : '批量翻译项目技能'"
    size="md"
    :confirm="{
      text: '后台翻译',
      disabled: !batchChannel || !batchModel || !batchTargets.length || translationInProgress || batchRunning,
      loading: batchStarting
    }"
    cancel-text="关闭"
    @confirm="translateAllSkills"
  >
    <p class="mb-4 text-sm text-muted-foreground">
      将在后台翻译 {{ batchTargets.length }} 项尚无译文的项目技能。关闭页面不会中断任务，失败项不会自动重试。
    </p>
    <details v-if="batchTargets.length" class="mb-3 text-sm">
      <summary>核对翻译范围（{{ batchTargets.length }} 项）</summary>
      <p class="max-h-32 overflow-auto break-all">{{ batchTargets.map(item => item.name).join('、') }}</p>
    </details>
    <UiSelect
      v-model="batchChannel"
      :items="translationChannelOptions"
      item-title="title"
      item-value="value"
      label="翻译协议 / 渠道"
      :disabled="batchRunning || batchStarting"
    />
    <UiSelect
      v-model="batchModel"
      searchable
      creatable
      :items="batchModelOptions"
      item-title="title"
      item-value="value"
      label="翻译模型"
      :disabled="batchRunning || batchStarting"
      :loading="batchConfigLoading"
      :error-messages="!batchModel ? batchConfigError || undefined : undefined"
    />
    <p v-if="batchModel && batchConfigError" class="mt-2 text-xs text-muted-foreground">
      上游模型列表未能获取，可以继续使用已选模型。
    </p>
    <UiAlert v-if="batchStartError" type="error" class="mt-3">{{ batchStartError }}</UiAlert>
  </AppDialog>
</template>

<script setup lang="ts">
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import {
  batchRunning,
  batchStarting,
  translationInProgress
} from '@/features/extensions/skills/composables/translationBatch'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { batch, channels } = useSkillsPage()
const {
  batchDialog,
  batchChannel,
  batchModel,
  batchModelOptions,
  batchConfigLoading,
  batchConfigError,
  batchStartError,
  batchNames,
  batchTargets,
  translateAllSkills
} = batch
const { translationChannelOptions } = channels
</script>
