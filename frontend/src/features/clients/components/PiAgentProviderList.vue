<template>
  <UiCard class="provider-list-card" elevation="0">
    <div class="agent-config-panel-header">
      <div class="agent-config-panel-title">供应商</div>
      <UiButton icon="mdi-plus" size="small" variant="text" title="添加供应商" aria-label="添加供应商" @click="emit('add')" />
    </div>
    <hr class="border-0 border-t border-border" />
    <UiList v-if="providers.length" density="comfortable" nav class="py-2">
      <UiListItem v-for="provider in providers" :key="provider.localId" :active="selectedProviderId === provider.localId" :title="provider.name || provider.id" :subtitle="provider.id" rounded="sm" @click="emit('select', provider.localId)">
        <template #prepend><UiIcon size="20">mdi-server-network</UiIcon></template>
        <template #append>
          <UiBadge v-if="provider.apiKeyPresent" size="x-small" color="success" label>密钥</UiBadge>
          <UiBadge v-else-if="provider.hasOAuth" size="x-small" color="info" label>OAuth</UiBadge>
        </template>
      </UiListItem>
    </UiList>
    <EmptyState v-else variant="inline" icon="mdi-server-network" title="尚未配置供应商" description="添加供应商后即可填写协议、密钥与模型。">
      <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="emit('add')">添加供应商</UiButton>
    </EmptyState>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiList from '@/shared/ui/navigation/List.vue'
import UiListItem from '@/shared/ui/navigation/ListItem.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import type { EditableProvider } from '@/features/clients/utils/piAgentDraft'

defineProps<{ providers: EditableProvider[]; selectedProviderId: string }>()
const emit = defineEmits<{ select: [localId: string]; add: [] }>()
</script>
