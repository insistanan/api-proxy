<template>
  <MasterDetail :label="label" :active="editing">
    <template #list="{ inspect }">
      <UiCard class="provider-list-card">
        <div class="agent-config-panel-header">
          <div class="agent-config-panel-title">{{ label }}</div>
          <UiButton
            icon="mdi-plus"
            size="small"
            variant="text"
            :title="addLabel"
            :aria-label="addLabel"
            @click="
              () => {
                emit('add')
                inspect()
              }
            "
          />
        </div>
        <hr class="border-0 border-t border-border" />
        <UiList v-if="providers.length" nav class="py-2">
          <UiListItem
            v-for="provider in providers"
            :key="provider.key"
            :active="selected === provider.key"
            :title="provider.title"
            :subtitle="provider.id"
            rounded="sm"
            @click="
              () => {
                emit('select', provider.key)
                inspect()
              }
            "
          >
            <template #prepend><UiIcon size="20">mdi-server-network</UiIcon></template>
            <template #append>
              <UiBadge v-if="provider.badge" size="x-small" :color="provider.badge.color" label>{{
                provider.badge.text
              }}</UiBadge>
            </template>
          </UiListItem>
        </UiList>
        <EmptyState
          v-else
          variant="inline"
          icon="mdi-server-network"
          :title="'尚未配置' + label"
          :description="description"
        >
          <UiButton
            size="small"
            color="primary"
            variant="tonal"
            prepend-icon="mdi-plus"
            @click="
              () => {
                emit('add')
                inspect()
              }
            "
            >{{ addLabel }}</UiButton
          >
        </EmptyState>
      </UiCard>
    </template>
    <div class="min-w-0">
      <slot v-if="editing"></slot>
      <UiCard v-else class="empty-editor" :class="!$slots.empty && 'flex items-center justify-center text-center p-8'">
        <slot name="empty">
          <div>
            <UiIcon size="44" color="primary" class="mb-3">mdi-cog</UiIcon>
            <div class="text-base font-medium font-bold">选择或添加一个提供商</div>
          </div>
        </slot>
      </UiCard>
    </div>
  </MasterDetail>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import MasterDetail from '@/shared/components/layout/MasterDetail.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiList from '@/shared/ui/navigation/List.vue'
import UiListItem from '@/shared/ui/navigation/ListItem.vue'

const props = withDefaults(
  defineProps<{
    providers: { key: string; id: string; title: string; badge?: { text: string; color?: string } }[]
    selected: string
    editing: boolean
    label?: string
    description?: string
  }>(),
  { label: '提供商' }
)
const emit = defineEmits<{ select: [key: string]; add: [] }>()
const addLabel = computed(() => '添加' + props.label)
</script>
