<template>
  <div class="grid grid-cols-12 gap-4">
    <UiInput
      v-model.trim="model.key"
      class="min-w-0 col-span-12 sm:col-span-6"
      label="模型标识"
      density="comfortable"
      placeholder="例如 deepseek-v4-pro"
    />
    <UiInput
      v-model.trim="model.name"
      class="min-w-0 col-span-12 sm:col-span-6"
      label="显示名称"
      density="comfortable"
      placeholder="例如 DeepSeek V4 Pro"
    />
    <UiInput
      v-model.trim="model.apiModelId"
      class="min-w-0 col-span-12"
      label="上游模型 ID（可选）"
      density="comfortable"
      placeholder="留空时使用模型标识；用于上游名称与 OpenCode 名称不同的情况"
    />
    <UiInput
      v-model.number="model.contextLimit"
      class="min-w-0 col-span-12 sm:col-span-4"
      label="上下文长度"
      type="number"
      min="0"
      density="comfortable"
    />
    <UiInput
      v-model.number="model.inputLimit"
      class="min-w-0 col-span-12 sm:col-span-4"
      label="最大输入 Token"
      type="number"
      min="0"
      density="comfortable"
    />
    <UiInput
      v-model.number="model.outputLimit"
      class="min-w-0 col-span-12 sm:col-span-4"
      label="最大输出 Token"
      type="number"
      min="0"
      density="comfortable"
    />
    <div class="min-w-0 col-span-12 flex items-center">
      <UiSwitch v-model="model.supportsImage" label="支持图片输入（识图）" />
      <!-- V1 写入 options.attachment/modalities，V2 写入 capabilities.input/output；本项目有图片理解层兜底 -->
    </div>
  </div>

  <div v-if="showSignature" class="mt-3 flex flex-wrap items-center gap-3">
    <UiSelect
      v-model="model.thinkingSignature"
      label="历史思考签名"
      :items="signatureOptions"
      class="w-full sm:max-w-60"
    />
    <span class="text-xs text-muted-foreground"
      >跟随客户端会沿用提供商设置或自动判断。仅当该模型的所有候选渠道都接受无签名思考时，才允许回传。</span
    >
  </div>

  <!-- 思考等级：V2 写 variants 数组与模型 settings.reasoningEffort，读取时兼容 V1 的 variants 对象 -->
  <div class="variants-section mt-4">
    <div class="flex items-center justify-between mb-2">
      <div>
        <div class="text-sm font-medium font-bold">思考等级 Variants</div>
        <!-- 开启后可在 OpenCode TUI 中按 Ctrl+T 切换思考等级 -->
      </div>
      <UiSwitch v-model="model.variantsEnabled" aria-label="启用思考等级" />
    </div>
    <div class="flex flex-wrap items-center gap-3 mb-3">
      <UiSelect
        v-model="model.defaultReasoningEffort"
        label="默认思考等级"
        :items="defaultReasoningEfforts"
        item-title="title"
        item-value="value"
        style="max-width: 240px"
      />
      <span class="text-xs text-muted-foreground"
        >V2 写入 variants 数组与 settings.reasoningEffort；保存格式跟随已安装的 OpenCode 主版本</span
      >
    </div>
    <Transition name="ui-expand">
      <div v-show="model.variantsEnabled" class="variants-list pl-1">
        <div v-for="(variant, vi) in model.variants" :key="vi" class="variant-row flex items-center gap-2 mb-2">
          <UiCheckbox
            v-model="variant.enabled"
            :aria-label="'启用变体 ' + (variant.name || vi + 1)"
            density="compact"
            hide-details
            class="grow-0"
          />
          <UiInput
            v-model.trim="variant.name"
            label="变体名称"
            density="compact"
            hide-details
            style="max-width: 160px"
            placeholder="high"
          />
          <UiSelect
            v-model="variant.reasoningEffort"
            label="reasoningEffort"
            :items="reasoningEfforts"
            item-title="title"
            item-value="value"
            style="max-width: 200px"
          />
          <UiButton
            icon="mdi-delete"
            :aria-label="'删除变体 ' + (variant.name || vi + 1)"
            size="x-small"
            variant="text"
            @click="model.variants.splice(vi, 1)"
          />
        </div>
        <UiButton
          size="small"
          variant="tonal"
          prepend-icon="mdi-plus"
          @click="model.variants.push({ name: '', reasoningEffort: 'medium', enabled: true })"
          >添加变体</UiButton
        >
      </div>
    </Transition>
  </div>

  <div class="min-w-0 col-span-12 p-0 mt-4">
    <JsonPreviewTrigger :data="model.optionsText" title="OpenCode 模型选项"
      ><UiTextarea
        v-model="model.optionsText"
        label="模型高级 options JSON"
        rows="3"
        auto-grow
        placeholder='{ "key": "value" }'
    /></JsonPreviewTrigger>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import { reasoningEfforts, type EditableModel } from '@/features/clients/utils/openCodeDraft'

const model = defineModel<EditableModel>({ required: true })
defineProps<{ showSignature: boolean }>()
const signatureOptions = [
  { title: '跟随客户端', value: 'inherit' },
  { title: '允许无签名思考', value: 'allow' },
  { title: '要求签名', value: 'require' }
]
// 默认思考等级可以为空，表示沿用模型自身的默认设置。
const defaultReasoningEfforts = [{ title: '不设置（跟随模型默认）', value: '' }, ...reasoningEfforts]
</script>

<style scoped>
@reference "@/styles/index.css";

.variants-section {
  @apply [border:1px_solid_color-mix(in_srgb,_var(--foreground)_12%,_transparent)] rounded-control [padding:12px_16px];
}
.variant-row {
  @apply flex-wrap;
}
</style>
