<template>
  <AppDialog v-model="batchResultDialog" :title="batchResultLabel" size="md">
    <p v-if="batchResult" class="text-sm">
      成功 {{ batchResult.succeeded }} 条，失败 {{ batchResult.failures.length }} 条，跳过
      {{ batchResult.skipped }} 条，未处理 {{ batchResult.remaining }} 条。
    </p>
    <p v-if="batchResult?.failures.length" class="mt-2 text-xs text-muted-foreground">
      请核对下列失败原因，重新发起翻译时会跳过已有译文的项目技能。
    </p>
    <ul class="mt-3 space-y-2 text-sm">
      <li v-for="failure in batchResult?.failures" :key="failure.name" class="[overflow-wrap:anywhere]">
        {{ failure.name }}：{{ failure.error }}
      </li>
    </ul>
    <template #actions><UiButton color="primary" @click="batchResultDialog = false">知道了</UiButton></template>
  </AppDialog>
</template>

<script setup lang="ts">
import { batchResultLabel } from '@/features/extensions/skills/composables/translationBatch'
import UiButton from '@/shared/ui/button/Button.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { batch } = useSkillsPage()
const { batchResultDialog, batchResult } = batch
</script>
