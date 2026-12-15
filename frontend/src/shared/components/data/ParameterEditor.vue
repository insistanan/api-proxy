<template>
  <div class="flex min-w-0 flex-col gap-3">
    <div v-for="(row, index) in modelValue" :key="index" class="flex items-start gap-2">
      <div class="grid min-w-0 flex-1 grid-cols-1 gap-3 sm:grid-cols-2">
        <div class="min-w-0">
          <div class="mb-1 flex min-h-7 items-center gap-1">
            <span :id="`${id}-${index}-name`" class="text-xs font-medium text-muted-foreground">参数名</span>
            <HelpTip v-if="presetFor(row.key)" :text="presetFor(row.key)!.description" :label="`${row.key} 参数说明`" />
          </div>
          <Select
            :model-value="row.key"
            :items="availablePresets(row.key)"
            :aria-labelledby="`${id}-${index}-name`"
            aria-label="参数名"
            placeholder="选择或输入参数名"
            searchable
            editable
            @update:model-value="updateRow(index, 'key', $event)"
          >
            <template #item="{ item }">
              <span class="flex min-w-0 items-center justify-between gap-2">
                <span class="font-mono text-xs">{{ item.value }}</span>
                <span class="truncate text-xs text-muted-foreground">{{ item.subtitle }}</span>
              </span>
            </template>
            <template #no-data>直接输入自定义参数名</template>
          </Select>
        </div>
        <div class="min-w-0">
          <div class="mb-1 flex min-h-7 items-center gap-1">
            <span :id="`${id}-${index}-value`" class="text-xs font-medium text-muted-foreground">参数值</span>
          </div>
          <Select
            v-if="presetFor(row.key)?.values.length"
            :key="row.key"
            :model-value="row.value"
            :items="presetFor(row.key)!.values"
            :aria-labelledby="`${id}-${index}-value`"
            aria-label="参数值"
            placeholder="选择推荐值或直接输入"
            searchable
            editable
            @update:model-value="updateRow(index, 'value', $event)"
          >
            <template #no-data>直接输入参数值</template>
          </Select>
          <Input
            v-else
            :model-value="row.value"
            :aria-labelledby="`${id}-${index}-value`"
            aria-label="参数值"
            placeholder="输入参数值，支持 JSON"
            hide-details
            @update:model-value="updateRow(index, 'value', $event)"
          />
        </div>
      </div>
      <JsonPreviewTrigger
        v-if="row.value && /^[\[{]/.test(row.value.trim())"
        class="mt-8"
        :data="row.value"
        :title="row.key || '参数值'"
      />
      <Button
        icon
        variant="text"
        color="error"
        class="mt-8 shrink-0"
        :aria-label="`删除参数 ${row.key || index + 1}`"
        @click="emit('remove', index)"
      >
        <Icon icon="mdi-delete" size="small" />
      </Button>
    </div>
    <div v-if="error" class="text-xs text-destructive" data-form-error="true" tabindex="-1" role="alert">
      {{ error }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { useId } from 'vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import Button from '@/shared/ui/button/Button.vue'
import Input from '@/shared/ui/field/Input.vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import HelpTip from '@/shared/ui/overlay/HelpTip.vue'
import Select from '@/shared/ui/select/Select.vue'

export type ParameterRow = { key: string; value: string }
export type ParameterPreset = { key: string; title: string; description: string; values: readonly string[] }

const props = defineProps<{
  modelValue: ParameterRow[]
  presets: readonly ParameterPreset[]
  error?: string
}>()
const emit = defineEmits<{
  'update:modelValue': [rows: ParameterRow[]]
  change: []
  remove: [index: number]
}>()
const id = useId()
const presetFor = (key: string) => props.presets.find(preset => preset.key === key.trim())
function availablePresets(currentKey: string) {
  return props.presets
    .filter(preset => preset.key === currentKey.trim() || !props.modelValue.some(row => row.key.trim() === preset.key))
    .map(preset => ({ title: preset.key, value: preset.key, subtitle: preset.title }))
}
function updateRow(index: number, field: keyof ParameterRow, value: unknown) {
  const rows = props.modelValue.map((row, position) =>
    position === index ? { ...row, [field]: String(value ?? '') } : row
  )
  emit('update:modelValue', rows)
  emit('change')
}
</script>
