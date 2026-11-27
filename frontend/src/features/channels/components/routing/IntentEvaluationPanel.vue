<template>
  <UiAccordionItem title="独立样本路由评测">
    <div class="intent-stack p-4">
      <p class="text-xs text-muted-foreground">
        使用已批准的 eval
        样本，按当前草稿执行与真实新任务相同的识别、难度判断和分组选择；不模拟会话驻留或调用任务模型。向量与辅助模型会产生实际调用。
      </p>
      <DatasetPicker v-model="evaluationDatasets" kind="intent" :multiple="false" :refresh-key="datasetRefresh" />
      <UiButton
        variant="tonal"
        :loading="evaluating"
        :disabled="
          evaluating ||
          !evaluationDatasets.length ||
          !!vectorReason ||
          !!classifierReason ||
          !!indexError ||
          indexChecking ||
          preparing
        "
        @click="emit('evaluate')"
        >评测当前路由方案</UiButton
      >
      <UiAlert v-if="evaluation" type="info" variant="tonal"
        >类别正确 {{ evaluation.correct }} / {{ evaluation.total }}；未选组
        {{ evaluation.unmatched }}；类别错误且已选组 {{ evaluation.wrongRoutes }}；调用失败
        {{ evaluation.failures }}；总耗时 {{ evaluation.durationMs }} ms。未选组包含拒识和能力未覆盖。</UiAlert
      >
      <details v-if="evaluation">
        <summary>查看各样本结果</summary>
        <ul class="mt-3 space-y-2 text-xs">
          <li v-for="item in evaluation.cases" :key="item.id">
            {{ item.id }}：预期 {{ taskName(item.expected) || '拒识' }} →
            {{ taskName(item.actual) || '未识别' }}；{{ poolName(item.poolId) }}；{{ tierName(item.tier) }}；{{
              item.durationMs
            }}
            ms<span v-if="item.error" class="text-destructive">；{{ item.error }}</span>
          </li>
        </ul>
      </details>
    </div>
  </UiAccordionItem>
</template>
<script setup lang="ts">
import { toRef } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import type { IntentEvaluation, IntentTask } from '@/features/channels/services/intent'
import { useIntentLabels } from '@/features/channels/composables/useIntentLabels'
import { DatasetPicker } from '@/features/extensions/datasets/ui'

const props = defineProps<{
  evaluating: boolean
  evaluation?: IntentEvaluation
  datasetRefresh: number
  pools: { id: string; name: string }[]
  tasks: IntentTask[]
  vectorReason: string
  classifierReason: string
  indexError: string
  indexChecking: boolean
  preparing: boolean
}>()
const evaluationDatasets = defineModel<string[]>({ required: true })
const emit = defineEmits<{ evaluate: [] }>()
const { poolName, taskName, tierName } = useIntentLabels(toRef(() => props.pools), toRef(() => props.tasks))
</script>
<style scoped>
@reference "@/styles/index.css";

.intent-stack {
  @apply grid min-w-0 gap-4;
}
</style>
