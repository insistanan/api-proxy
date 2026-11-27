<template>
  <UiAccordionItem title="测试匹配">
    <section class="intent-stack px-4 pt-3 pb-4" aria-label="测试匹配">
      <UiSelect
        :model-value="previewModel"
        searchable
        creatable
        :items="requestModels"
        :return-object="false"
        label="请求模型"
        placeholder="选择或输入模型"
        clearable
        @update:model-value="previewModel = $event || ''"
      />
      <UiTextarea v-model="previewText" label="任务内容" rows="3" placeholder="例如：排查并修复 Go 服务中的并发死锁" />
      <div class="flex flex-wrap items-center gap-3">
        <UiButton
          variant="tonal"
          :loading="previewing"
          :disabled="!previewText.trim() || !!vectorReason || !!classifierReason || !!indexError || indexChecking"
          @click="emit('preview')"
          >开始测试</UiButton
        >
        <span v-if="usesModels" class="text-xs text-muted-foreground">测试将调用配置的识别模型</span>
      </div>
      <UiAlert v-if="decision?.routing" type="info" variant="tonal">
        请求模型：{{ decision.routing.requestedModel }}；原路由分组：{{
          decision.routing.originalPools.join('、') || '无'
        }}；本次预览分组：{{ decision.routing.selectedPools.join('、') || '无' }}。
        <div v-for="(candidate, index) in decision.routing.candidates" :key="index">
          {{ candidate.channel }} → {{ candidate.model }}
        </div>
      </UiAlert>
      <p v-if="decision?.trace?.stages?.length" class="text-sm">
        {{
          decision.trace.stages
            .map(stage => `${stageTitles[stage.stage] ?? stage.stage}：${stage.matched ? '已识别' : '未可靠识别'}`)
            .join(' → ')
        }}
      </p>
      <IntentMatchTrace v-if="decision" :decision="decision" :tasks="tasks" preview />
    </section>
  </UiAccordionItem>
</template>
<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import type { IntentDecision, IntentTask } from '@/features/channels/services/intent'
import { stageTitles } from '@/features/channels/composables/useIntentRecognition'
import IntentMatchTrace from '@/features/channels/components/routing/IntentMatchTrace.vue'

defineProps<{
  previewing: boolean
  requestModels: string[]
  decision?: IntentDecision
  tasks: IntentTask[]
  usesModels: boolean
  vectorReason: string
  classifierReason: string
  indexError: string
  indexChecking: boolean
}>()
const previewText = defineModel<string>('previewText', { required: true })
const previewModel = defineModel<string>('previewModel', { required: true })
const emit = defineEmits<{ preview: [] }>()
</script>
<style scoped>
@reference "@/styles/index.css";

.intent-stack {
  @apply grid min-w-0 gap-4;
}
</style>
