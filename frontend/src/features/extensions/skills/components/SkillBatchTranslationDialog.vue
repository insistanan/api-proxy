<template>
  <AppDialog v-model="batchDialog" :title="batchNames ? `批量翻译选中的 ${batchNames.length} 个技能` : '批量翻译项目技能'" size="md">
    <p class="mb-4 text-sm text-muted-foreground">
      将在后台翻译 {{ batchTargets.length }} 项尚无译文的项目技能。关闭页面不会中断任务，失败项不会自动重试。
    </p>
    <UiSelect
      v-model="batchChannel"
      :items="translationChannelOptions"
      item-title="title"
      item-value="value"
      label="翻译协议 / 渠道"
      :disabled="batchRunning"
    />
    <UiSelect
      v-model="batchModel"
      searchable
      creatable
      :items="batchModelOptions"
      item-title="title"
      item-value="value"
      label="翻译模型"
      :disabled="batchRunning"
      :loading="batchConfigLoading"
      :error-messages="!batchModel ? batchConfigError || undefined : undefined"
    />
    <p v-if="batchModel && batchConfigError" class="mt-2 text-xs text-muted-foreground">
      上游模型列表未能获取，可以继续使用已选模型。
    </p>
    <UiAlert v-if="batchStartError" type="error" class="mt-3">{{ batchStartError }}</UiAlert>
    <template #actions>
      <UiButton variant="text" @click="batchDialog = false">关闭</UiButton>
      <UiButton
        color="primary"
        :disabled="!batchChannel || !batchModel || !batchTargets.length || translationInProgress || batchRunning"
        :loading="batchStarting"
        @click="translateAllSkills"
        >后台翻译</UiButton
      >
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { batchRunning, batchStarting, translationInProgress } from '@/features/extensions/skills/composables/translationBatch'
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
