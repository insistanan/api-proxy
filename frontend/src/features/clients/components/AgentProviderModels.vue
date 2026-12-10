<template>
  <div class="flex items-center justify-between mb-3" :class="headerSpacing">
    <div class="text-base font-medium font-bold">模型</div>
    <div class="flex gap-2">
      <UiButton size="small" color="secondary" variant="tonal" prepend-icon="mdi-download" :disabled="!canImport" @click="emit('import')">导入本代理模型</UiButton>
      <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="emit('add')">添加模型</UiButton>
    </div>
  </div>
  <EmptyState v-if="!models?.length" variant="inline" icon="mdi-format-list-bulleted" :title="emptyTitle" />
  <UiAccordion v-else :multiple="multiple" class="model-panels">
    <UiAccordionItem v-for="(model, index) in models" :key="modelKey ? modelKey(model) : index">
      <template #title>
        <div class="flex items-center gap-2 overflow-hidden">
          <span class="font-medium truncate">{{ model.name || modelId(model) || '新模型' }}</span>
          <span v-if="modelId(model)" class="text-xs text-muted-foreground truncate">{{ modelId(model) }}</span>
        </div>
      </template>
      <div class="px-4 pb-4">
        <slot :model="model"></slot>
        <div class="flex justify-end" :class="removeSpacing">
          <UiButton size="small" color="error" variant="text" prepend-icon="mdi-delete" @click="emit('remove', model, index)">删除模型</UiButton>
        </div>
      </div>
    </UiAccordionItem>
  </UiAccordion>
</template>

<script setup lang="ts" generic="Model extends { name?: string }">
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'

withDefaults(defineProps<{
  models?: Model[]
  modelId: (model: Model) => string
  modelKey?: (model: Model) => string
  canImport: boolean
  emptyTitle: string
  headerSpacing?: string
  removeSpacing?: string
  multiple?: boolean
}>(), { headerSpacing: 'mt-7', removeSpacing: 'mt-2' })
const emit = defineEmits<{ add: []; import: []; remove: [model: Model, index: number] }>()
</script>
