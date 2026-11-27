<template>
  <AppDialog v-model="batchResultDialog" title="批量翻译完成" size="md">
    <p v-if="batchResult" class="text-sm">
      成功 {{ batchResult.succeeded }} 条，失败 {{ batchResult.failures.length }} 条，跳过
      {{ batchResult.skipped }} 条。
    </p>
    <p v-if="batchResult?.failures.length" class="mt-2 text-xs text-muted-foreground">
      失败项最多重试一次，不再自动重试；已落盘的操作不会重复提交。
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
import UiButton from '@/shared/ui/button/Button.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { batch } = useSkillsPage()
const { batchResultDialog, batchResult } = batch
</script>
