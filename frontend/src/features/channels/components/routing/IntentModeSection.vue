<template>
  <section v-if="draft" class="intent-stack" aria-labelledby="intent-step-routing">
    <div class="intent-section-heading">
      <h3 id="intent-step-routing">识别方式</h3>
    </div>
    <div class="intent-strategies" role="radiogroup" aria-labelledby="intent-step-routing">
      <label
        v-for="mode in simpleModes"
        :key="mode.value"
        class="intent-strategy"
        :class="{ 'intent-strategy-selected': simpleMode === mode.value }"
      >
        <input
          type="radio"
          :name="modeGroupId"
          :value="mode.value"
          :checked="simpleMode === mode.value"
          :disabled="saving || indexing"
          class="size-4 shrink-0 accent-primary"
          @change="emit('choose', mode.value)"
        />
        <span
          ><span class="block">{{ mode.title }}</span
          ><span class="mt-1 block text-xs text-muted-foreground">{{ mode.description }}</span></span
        >
      </label>
    </div>
    <div
      v-if="simpleMode === 'hybrid' || usesEmbedding || usesAssistant || simpleMode === 'custom'"
      class="intent-model-settings"
    >
      <template v-if="simpleMode === 'hybrid'">
        <UiSelect
          :model-value="hybridCombination"
          :items="hybridCombinations"
          label="混合组合"
          @update:model-value="emit('select-hybrid-combination', $event)"
        />
      </template>
      <template v-if="usesEmbedding">
        <UiSelect
          :model-value="draft.embeddingSource"
          :items="[
            { title: '一键下载本地模型', value: 'local' },
            { title: '使用已配置的 Embeddings 渠道', value: 'remote' }
          ]"
          label="向量模型来源"
          @update:model-value="emit('select-embedding-source', $event)"
        />
        <template v-if="draft.embeddingSource === 'local'">
          <p class="text-sm">
            {{ localStatus?.platform }} · {{ localStatus?.ready ? '本地模型已就绪' : '需要准备本地模型'
            }}<span v-if="draft.embeddingModel"> · {{ draft.embeddingModel }}</span>
          </p>
          <UiAccordion variant="accordion"
            ><UiAccordionItem title="模型管理与下载设置"
              ><div class="p-4">
                <LocalEmbeddingSettings @status="emit('status', $event)" @busy="emit('busy', $event)" /></div
            ></UiAccordionItem>
          </UiAccordion>
        </template>
        <ChannelPicker
          v-else
          v-model="draft.embeddingChannel"
          v-model:selected-model="draft.embeddingModel"
          :options="embeddingOptions"
          show-model
          model-label="向量模型"
          :disabled="saving || indexing"
        />
        <p v-if="vectorReason" class="text-sm text-warning">{{ vectorReason }}</p>
        <p class="text-xs text-muted-foreground">
          {{
            draft.datasetIds?.length
              ? '将使用所选数据集，仅已批准的样本参与索引。'
              : '准备操作将采用内置意图样本 v3，并完成模型下载、预热和索引构建；工具风险样本需另行审核。'
          }}
        </p>
        <UiAccordion variant="accordion"
          ><UiAccordionItem title="选择自定义数据集"
            ><div class="p-4">
              <DatasetPicker
                v-model="draft.datasetIds"
                kind="intent"
                :multiple="false"
                :profile="embeddingProfile"
                :refresh-key="datasetRefresh"
              /></div></UiAccordionItem
        ></UiAccordion>
        <UiAlert v-if="indexError" type="warning" variant="tonal">{{ indexError }}</UiAlert>
        <div>
          <UiButton
            variant="tonal"
            :loading="preparing || indexing"
            :disabled="preparing || indexing || localBusy || (draft.embeddingSource === 'remote' && !!vectorReason)"
            @click="emit('prepare')"
            >{{ draft.embeddingSource === 'local' ? '准备本地模型和意图索引' : '准备意图样本和索引' }}</UiButton
          >
        </div>
      </template>
      <template v-if="usesAssistant">
        <UiSelect
          :model-value="draft.classifier"
          :items="assistantClassifiers"
          label="判断类型"
          @update:model-value="emit('select-classifier', $event)"
        />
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
            :disabled="saving || indexing"
          />
        </template>
      </template>
      <div v-if="simpleMode === 'custom'" class="flex flex-wrap items-center gap-3">
        <span class="text-sm text-muted-foreground">当前使用自定义模式：{{ strategyTitle(draft.strategy) }}</span>
        <UiButton variant="tonal" size="small" @click="emit('update:simpleMode', 'builtin')"
          >改用内置规则与分组能力</UiButton
        >
      </div>
    </div>
  </section>
</template>
<script setup lang="ts">
import { useId } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import type { ChannelSelectionOption } from '@/types/channel-selection'
import type { EmbeddingProfile } from '@/types'
import type { ClassifierOption, IntentConfig, LocalStatus } from '@/features/channels/services/intent'
import {
  assistantClassifiers,
  hybridCombinations,
  simpleModes,
  strategyTitle,
  type IntentSimpleMode
} from '@/features/channels/composables/useIntentRecognition'
import LocalEmbeddingSettings from '@/features/channels/components/routing/LocalEmbeddingSettings.vue'
import ChannelPicker from '@/shared/components/domain/ChannelPicker.vue'
import { DatasetPicker } from '@/features/extensions/datasets/ui'

defineProps<{
  simpleMode: IntentSimpleMode
  usesEmbedding: boolean
  usesAssistant: boolean
  usesDecisions: boolean
  hybridCombination: string
  embeddingOptions: ChannelSelectionOption[]
  classifierOptions: ClassifierOption[]
  localStatus?: LocalStatus
  localBusy: boolean
  vectorReason: string
  embeddingProfile: EmbeddingProfile
  datasetRefresh: number
  indexError: string
  saving: boolean
  indexing: boolean
  preparing: boolean
}>()
const draft = defineModel<IntentConfig | undefined>('draft', { required: true })
const emit = defineEmits<{
  choose: [mode: NonNullable<IntentConfig['recognitionMode']>]
  'update:simpleMode': [mode: IntentSimpleMode]
  'select-hybrid-combination': [value: string]
  'select-embedding-source': [source: 'local' | 'remote']
  'select-classifier': [classifier: IntentConfig['classifier']]
  status: [status: LocalStatus]
  busy: [busy: boolean]
  prepare: []
}>()
const modeGroupId = useId()
</script>
<style scoped>
@reference "@/styles/index.css";

.intent-stack {
  @apply grid min-w-0 gap-4;
}
.intent-section-heading {
  @apply flex flex-wrap items-center justify-between gap-3;
}
.intent-section-heading h3 {
  @apply text-sm font-semibold;
}
.intent-strategies {
  @apply grid grid-cols-4 gap-2;
}
.intent-strategy {
  @apply flex min-w-0 cursor-pointer items-center gap-2 rounded-control border border-border px-3 py-3 text-sm transition-colors hover:bg-muted/30;
}
.intent-strategy-selected {
  @apply border-primary/50 bg-primary/5;
}
.intent-strategy:focus-within {
  @apply outline-2 outline-offset-2 outline-ring;
}
.intent-strategy:has(input:disabled) {
  @apply cursor-not-allowed opacity-50;
}
.intent-model-settings {
  @apply grid min-w-0 gap-4 border-l-2 border-border pl-4;
}
@media (max-width: 900px) {
  .intent-strategies {
    @apply grid-cols-2;
  }
}
@media (max-width: 550px) {
  .intent-strategy {
    @apply gap-1.5 px-2.5;
  }
}
</style>
