<template>
  <UiAccordionItem title="高级设置">
    <div v-if="draft" class="px-4 pt-3 pb-4">
      <div class="intent-stack">
        <UiSelect
          v-if="simpleMode === 'custom'"
          v-model="draft.strategy"
          :items="strategies"
          label="自定义匹配模式"
          item-title="title"
          item-value="value"
        />
        <template v-if="draft.strategy !== 'auto'">
          <UiAlert v-if="!draft.routes.length" type="info" variant="tonal">添加规则映射后即可启用。</UiAlert>
          <div class="flex flex-wrap items-center justify-between gap-3">
            <h3 class="text-base font-medium">{{ draft.strategy === 'regex' ? '正则规则' : '规则映射' }}</h3>
            <UiButton variant="tonal" size="small" :disabled="saving" @click="emit('add-route')">添加映射</UiButton>
          </div>
          <UiAccordion variant="accordion" class="mb-5">
            <UiAccordionItem v-for="(route, index) in draft.routes" :key="index">
              <summary class="cursor-pointer px-4 py-3 font-medium">
                {{ poolName(route.poolId) }} · {{ route.description || route.id || '待配置' }}
              </summary>
              <div class="px-4 pb-4">
                <div class="intent-stack pt-2">
                  <UiSelect
                    v-model="route.poolId"
                    :items="pools"
                    item-title="name"
                    item-value="id"
                    label="目标分组"
                  />
                  <UiInput v-model="route.description" label="任务说明" />
                  <UiInput
                    v-if="draft.strategy === 'semantic'"
                    v-model="route.label"
                    label="数据集类别"
                    hint="与样本 label 一致，留空使用映射 ID"
                    persistent-hint
                  />
                  <UiTextarea
                    v-if="draft.strategy === 'regex'"
                    :model-value="route.patterns.join('\n')"
                    label="正则表达式，每行一条"
                    rows="3"
                    @update:model-value="route.patterns = lines($event)"
                  />
                  <UiTextarea
                    v-if="draft.strategy === 'semantic' && !draft.datasetIds?.length"
                    :model-value="route.examples.join('\n')"
                    label="任务例句，每行一句"
                    rows="3"
                    @update:model-value="route.examples = lines($event)"
                  />
                  <UiSelect v-model="route.tier" :items="tiers" label="难度等级" />
                  <UiInput
                    v-if="draft.strategy === 'adaptive'"
                    v-model.number="route.cost"
                    type="number"
                    min="0"
                    label="相对成本"
                  />
                  <UiInput v-model="route.id" label="映射 ID" hint="已自动生成，用于稳定引用" persistent-hint />
                  <UiButton variant="text" color="error" @click="draft.routes.splice(index, 1)"
                    >移除映射</UiButton
                  >
                </div>
              </div>
            </UiAccordionItem>
          </UiAccordion>
        </template>
        <UiSelect
          v-if="simpleMode === 'custom' && draft.strategy === 'auto'"
          v-model="draft.taskMatcher"
          :items="[
            { title: '内置规则', value: 'builtin' },
            { title: '向量数据集', value: 'semantic' }
          ]"
          label="旧配置任务识别来源"
        />
        <UiSelect
          v-if="needsClassifier && simpleMode === 'custom'"
          :model-value="draft.classifier"
          :items="classifiers"
          label="旧配置判断方式"
          @update:model-value="emit('select-classifier', $event)"
        />
        <template v-if="needsClassifier && draft.classifier !== 'heuristic' && simpleMode === 'custom'">
          <UiAlert v-if="!classifierOptions.length" type="warning" variant="tonal">{{
            usesDecisions
              ? '没有可用的 Decisions 渠道，请先添加并启用渠道。'
              : '没有可用的辅助判断渠道，请先启用渠道并配置密钥。'
          }}</UiAlert>
          <template v-else>
            <ChannelPicker
              v-model="draft.classifierChannel"
              v-model:selected-model="draft.classifierModel"
              :options="classifierOptions"
              label="判断渠道"
              show-model
              model-label="判断模型"
            />
          </template>
        </template>
        <UiAccordion variant="accordion">
          <UiAccordionItem title="会话稳定性"
            ><div class="px-4 pb-4">
              <div class="intent-fields">
                <UiInput
                  v-model.number="draft.minResidenceSeconds"
                  type="number"
                  min="30"
                  label="最短驻留时间（秒）"
                  hint="新任务至少在原组停留多久，避免反复切换；默认 300 秒。"
                  persistent-hint
                />
                <UiInput
                  v-model.number="draft.minTurns"
                  type="number"
                  min="1"
                  label="切换前最少用户轮次"
                  hint="至少完成多少轮后才重新判断分组；默认 4 轮。工具续轮始终保护原来源。"
                  persistent-hint
                />
              </div>
              <UiSwitch
                v-if="draft.strategy === 'auto'"
                v-model="draft.useFeedback"
                label="同能力分组参考反馈与相对成本"
                hide-details
              />
              <UiSwitch
                v-if="draft.strategy === 'adaptive'"
                v-model="draft.observeOnly"
                label="自适应选组仅观察建议"
                hide-details
              /></div
          ></UiAccordionItem>
          <UiAccordionItem title="未命中与失败"
            ><div class="px-4 pb-4">
              <div class="intent-stack">
                <UiSelect
                  v-model="draft.unmatched"
                  :items="[
                    { title: '沿用客户端模型的原路由', value: 'original' },
                    { title: '返回未命中错误', value: 'error' },
                    { title: '使用指定分组', value: 'fallback' }
                  ]"
                  label="识别不出来时"
                  hint="所有已选识别方式都未可靠命中时执行。"
                  persistent-hint
                />
                <UiSelect
                  v-if="draft.unmatched === 'fallback'"
                  v-model="draft.fallbackPoolId"
                  :items="pools"
                  item-title="name"
                  item-value="id"
                  label="未命中目标分组"
                />
                <UiSelect
                  v-model="draft.failurePolicy"
                  :items="[
                    { title: '沿用原路由并记录失败', value: 'keep' },
                    { title: '返回明确错误', value: 'error' }
                  ]"
                  label="辅助判断失败或超时"
                />
                <UiInput
                  v-model.number="draft.timeoutMs"
                  type="number"
                  min="100"
                  max="30000"
                  label="识别总超时（毫秒）"
                  hint="混合模式共用这个时间预算，超时视为调用失败。"
                  persistent-hint
                />
              </div></div
          ></UiAccordionItem>
          <UiAccordionItem v-if="usesEmbedding" title="高级向量参数"
            ><div class="px-4 pb-4">
              <div class="intent-stack">
                <EmbeddingProfileFields v-model="embeddingProfile" hide-timeout hide-source />
                <div class="intent-fields">
                  <UiInput
                    v-model.number="draft.threshold"
                    type="number"
                    min="0"
                    max="1"
                    step="0.01"
                    label="语义命中阈值"
                    hint="相似度低于此值不采纳；默认 0.75。"
                    persistent-hint
                  />
                  <UiInput
                    v-model.number="draft.switchMargin"
                    type="number"
                    min="0"
                    max="1"
                    step="0.01"
                    label="最小相似度差值"
                    hint="最佳与次佳类别太接近时不采纳；默认 0.15。"
                    persistent-hint
                  />
                </div>
                <div v-if="simpleMode === 'custom'">
                  <UiButton
                    variant="tonal"
                    :loading="indexing"
                    :disabled="saving || indexing || !!vectorReason"
                    @click="emit('build-index')"
                    >增量构建并发布索引</UiButton
                  >
                </div>
                <p class="text-xs text-muted-foreground">模型或前缀变化后需重新构建索引。</p>
              </div>
            </div></UiAccordionItem
          >
        </UiAccordion>
      </div>
    </div>
  </UiAccordionItem>
</template>
<script setup lang="ts">
import { toRef } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import type { EmbeddingProfile } from '@/types'
import type { ClassifierOption, IntentConfig } from '@/features/channels/services/intent'
import { classifiers, strategies, type IntentSimpleMode } from '@/features/channels/composables/useIntentRecognition'
import { tiers, useIntentLabels } from '@/features/channels/composables/useIntentLabels'
import ChannelPicker from '@/shared/components/domain/ChannelPicker.vue'
import { EmbeddingProfileFields } from '@/features/extensions/datasets/ui'

const props = defineProps<{
  simpleMode: IntentSimpleMode
  needsClassifier: boolean
  pools: { id: string; name: string }[]
  classifierOptions: ClassifierOption[]
  usesDecisions: boolean
  usesEmbedding: boolean
  indexing: boolean
  saving: boolean
  vectorReason: string
}>()
const draft = defineModel<IntentConfig | undefined>('draft', { required: true })
const embeddingProfile = defineModel<EmbeddingProfile>('embeddingProfile', { required: true })
const emit = defineEmits<{
  'add-route': []
  'select-classifier': [classifier: IntentConfig['classifier']]
  'build-index': []
}>()
const lines = (text: string | null) =>
  (text ?? '')
    .split('\n')
    .map(line => line.trim())
    .filter(Boolean)
const { poolName } = useIntentLabels(toRef(() => props.pools))
</script>
<style scoped>
@reference "@/styles/index.css";

.intent-stack {
  @apply grid min-w-0 gap-4;
}
.intent-fields {
  @apply grid grid-cols-2 gap-4;
}
@media (max-width: 550px) {
  .intent-fields {
    @apply grid-cols-1;
  }
}
</style>
