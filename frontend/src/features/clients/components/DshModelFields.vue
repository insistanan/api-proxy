<template>
  <div class="grid grid-cols-12 gap-4">
    <UiInput
      v-model.trim="model.id"
      class="min-w-0 col-span-12 sm:col-span-6"
      label="模型 ID"
      density="comfortable"
      placeholder="例如 opus、deepseek"
    />
    <UiInput
      v-model.trim="model.name"
      class="min-w-0 col-span-12 sm:col-span-6"
      label="显示名称"
      density="comfortable"
      placeholder="例如 Claude Opus"
    />
  </div>

  <!-- 输入模态 -->
  <div class="flex items-center gap-4 mt-3 mb-3">
    <span class="text-sm font-medium font-bold">输入模态</span>
    <UiCheckbox
      :model-value="model.input?.includes('text') ?? false"
      label="文本"
      density="compact"
      hide-details
      @update:model-value="setModelInput(model, 'text', !!$event)"
    />
    <UiCheckbox
      :model-value="model.input?.includes('image') ?? false"
      label="图片"
      density="compact"
      hide-details
      @update:model-value="setModelInput(model, 'image', !!$event)"
    />
  </div>

  <!-- 推理等级 -->
  <div class="reasoning-section mt-4">
    <div class="flex items-center justify-between mb-2">
      <div>
        <div class="text-sm font-medium font-bold">推理等级 (Reasoning Efforts)</div>
      </div>
      <UiSwitch
        :model-value="!!model.reasoningEfforts"
        :label="model.reasoningEfforts ? '支持' : '不支持'"
        @update:model-value="setModelReasoning(model, !!$event)"
      />
    </div>
    <Transition name="ui-expand">
      <div v-show="!!model.reasoningEfforts" class="reasoning-levels pl-1">
        <div v-for="level in reasoningLevels" :key="level.value" class="reasoning-row flex items-center gap-2 mb-2">
          <UiCheckbox
            :model-value="!!model.reasoningEfforts && level.value in model.reasoningEfforts"
            density="compact"
            hide-details
            class="grow-0"
            @update:model-value="setReasoningLevel(model, level.value, !!$event)"
          />
          <UiBadge :color="level.color" size="small" label>{{ level.title }}</UiBadge>
          <span class="text-xs text-muted-foreground">{{ level.description }}</span>
        </div>
      </div>
    </Transition>
  </div>

  <!-- 上下文与输出限制（对应 DSH settings.yaml 的 contextWindow / maxTokens 字段） -->
  <div class="grid grid-cols-12 gap-4 mt-4">
    <UiInput
      v-model.number="model.contextWindow"
      class="min-w-0 col-span-12 sm:col-span-6"
      label="最大上下文 (contextWindow)"
      density="comfortable"
      type="number"
      min="1"
      placeholder="例如 131072"
    />
    <UiInput
      v-model.number="model.maxTokens"
      class="min-w-0 col-span-12 sm:col-span-6"
      label="最大输出长度 (maxTokens)"
      density="comfortable"
      type="number"
      min="1"
      placeholder="例如 8192"
    />
  </div>
</template>

<script setup lang="ts">
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import type { DSHModel } from '@/types'

const model = defineModel<DSHModel>({ required: true })
const reasoningLevels = [
  { value: 'off', title: 'Off', color: 'grey', description: '关闭思考' },
  { value: 'medium', title: 'Medium', color: 'info', description: '中等推理强度' },
  { value: 'high', title: 'High', color: 'success', description: '高推理强度' },
  { value: 'max', title: 'Max', color: 'warning', description: '最大推理强度' }
]

// 直接编辑所属模型的草稿，避免同名模型跨提供商共享临时状态。
const setModelInput = (model: DSHModel, type: string, enabled: boolean) => {
  const values = new Set(model.input ?? [])
  if (enabled) values.add(type)
  else values.delete(type)
  model.input = [...values]
}
const setModelReasoning = (model: DSHModel, enabled: boolean) => {
  model.reasoningEfforts = enabled
    ? Object.fromEntries(reasoningLevels.map(level => [level.value, level.value === 'off' ? null : level.value]))
    : false
}
const setReasoningLevel = (model: DSHModel, level: string, enabled: boolean) => {
  const efforts = model.reasoningEfforts || {}
  if (enabled) efforts[level] = level === 'off' ? null : level
  else delete efforts[level]
  model.reasoningEfforts = efforts
}
</script>

<style scoped>
@reference "@/styles/index.css";

.reasoning-section {
  @apply [border:1px_solid_color-mix(in_srgb,_var(--foreground)_12%,_transparent)] rounded-control [padding:12px_16px];
}
.reasoning-row {
  @apply flex-nowrap;
}
</style>
