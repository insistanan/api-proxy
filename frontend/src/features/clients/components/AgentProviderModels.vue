<template>
  <div class="flex flex-wrap gap-2 items-center justify-between mb-3" :class="headerSpacing">
    <h3 class="text-base font-semibold break-all">{{ target }} · 模型（{{ models?.length ?? 0 }}）</h3>
    <div class="flex flex-wrap gap-2">
      <UiButton
        size="small"
        color="secondary"
        variant="tonal"
        prepend-icon="mdi-download"
        :disabled="!canImport"
        @click="requestImport"
        >导入本代理模型</UiButton
      >
      <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="emit('add')"
        >添加模型</UiButton
      >
    </div>
  </div>
  <EmptyState v-if="!models?.length" variant="inline" icon="mdi-format-list-bulleted" :title="emptyTitle" />
  <UiAccordion v-else :multiple="multiple" class="model-panels">
    <UiAccordionItem v-for="(model, index) in models" :key="modelKey ? modelKey(model) : index">
      <template #title>
        <span class="flex min-w-0 items-center gap-2 overflow-hidden">
          <span v-if="duplicates.has(modelId(model).trim())" class="shrink-0 text-destructive">重复标识</span>
          <span v-if="changed(model)" class="shrink-0 text-xs text-warning">未保存</span>
          <span class="font-medium truncate">{{ model.name || modelId(model) || '新模型' }}</span>
          <span v-if="modelId(model)" class="text-xs text-muted-foreground truncate">{{ modelId(model) }}</span>
          <UiButton
            icon="mdi-delete"
            color="error"
            variant="tonal"
            size="small"
            class="ml-auto cursor-pointer pointer-coarse:min-h-11"
            title="删除模型"
            :aria-label="`删除模型 ${modelId(model) || model.name || index + 1}`"
            @click.stop.prevent="requestRemove(model, index)"
          />
        </span>
      </template>
      <div class="px-4 pb-4">
        <slot :model="model" />
        <div class="flex justify-end" :class="removeSpacing">
          <UiButton
            size="small"
            color="error"
            variant="text"
            prepend-icon="mdi-delete"
            @click="requestRemove(model, index)"
            >删除模型</UiButton
          >
        </div>
      </div>
    </UiAccordionItem>
  </UiAccordion>
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts" generic="Model extends { name?: string }">
import { computed } from 'vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'

const props = withDefaults(
  defineProps<{
    target: string
    models?: Model[]
    baseline?: Model[]
    modelId: (model: Model) => string
    modelKey?: (model: Model) => string
    canImport: boolean
    emptyTitle: string
    headerSpacing?: string
    removeSpacing?: string
    multiple?: boolean
  }>(),
  { headerSpacing: 'mt-7', removeSpacing: 'mt-2' }
)
const emit = defineEmits<{ add: []; import: []; remove: [model: Model, index: number] }>()
const { askConfirm, dialog: confirmDialog } = useConfirm()
const originals = computed(
  () => new Map(props.baseline?.map(item => [props.modelId(item), JSON.stringify(item)] as const))
)
function changed(model: Model) {
  return originals.value.get(props.modelId(model)) !== JSON.stringify(model)
}
const duplicates = computed(() => {
  const seen = new Set<string>()
  const repeated = new Set<string>()
  for (const model of props.models ?? []) {
    const id = props.modelId(model).trim()
    if (id && seen.has(id)) repeated.add(id)
    seen.add(id)
  }
  return repeated
})
function requestImport() {
  if (!props.models?.length) return emit('import')
  askConfirm({
    message: `导入将替换 ${props.target} 草稿中的 ${props.models.length} 个模型及其选项。保存后生效。`,
    confirmText: '替换模型列表',
    action: () => emit('import')
  })
}
function requestRemove(model: Model, index: number) {
  askConfirm({
    message: `从 ${props.target} 移除模型“${props.modelId(model) || model.name || '未命名'}”及其选项？保存后生效。`,
    confirmText: '移除模型',
    action: () => emit('remove', model, index)
  })
}
</script>
