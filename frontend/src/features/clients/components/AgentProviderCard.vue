<template>
  <UiCard class="provider-editor-card">
    <div class="agent-config-panel-header">
      <div><div class="agent-config-panel-title">{{ title }}</div></div>
      <div class="agent-config-panel-actions">
        <slot name="actions"></slot>
        <UiButton color="error" variant="text" size="small" prepend-icon="mdi-delete" :disabled="removeDisabled" @click="emit('remove')">删除</UiButton>
      </div>
    </div>
    <hr class="border-0 border-t border-border" />
    <div class="p-4 p-5"><slot></slot></div>
    <slot name="footer"></slot>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'

defineProps<{ title: string; removeDisabled?: boolean }>()
const emit = defineEmits<{ remove: [] }>()
</script>
