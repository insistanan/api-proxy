<template>
  <UiCard class="conversation-toolbar mb-3 p-3" rounded="lg">
    <div class="conversation-filters">
      <UiInput
        v-if="!hideSearch"
        v-model="searchText"
        label="搜索对话"
        variant="outlined"
        density="compact"
        prepend-inner-icon="mdi-magnify"
        hide-details
        class="search-field"
        @keyup.enter="emit('refresh')"
      />

      <UiSelect
        v-model="kindFilter"
        :items="kindItems"
        label="类型"
        placeholder="全部类型"
        variant="outlined"
        density="compact"
        hide-details
        class="filter-field"
      />

      <UiSelect
        v-model="statusFilter"
        :items="statusItems"
        label="状态"
        variant="outlined"
        density="compact"
        hide-details
        class="filter-field"
      />

      <UiSelect
        v-model="orderMode"
        :items="orderItems"
        label="排序"
        variant="outlined"
        density="compact"
        hide-details
        class="order-field"
        prepend-inner-icon="mdi-sort"
      />

      <UiButton color="primary" prepend-icon="mdi-refresh" variant="tonal" :loading="loading" @click="emit('refresh')">
        刷新
      </UiButton>

      <div class="conversation-count text-sm text-muted-foreground">
        本页 {{ count }} 条 · 共 {{ total }} 条
      </div>

      <span class="h-5 w-px bg-border/80 hidden sm:inline-block" aria-hidden="true"></span>
      <UiButton color="error" prepend-icon="mdi-delete" variant="tonal" :disabled="count === 0" @click="emit('delete-all')">
        清空全部
      </UiButton>
    </div>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import type { ConversationKind } from '@/types'
import { API_TABS } from '@/features/channels'
import type { ConversationOrderMode, ConversationStatusFilter } from '@/features/observability/utils/conversationPresentation'

const searchText = defineModel<string>('searchText', { required: true })
const kindFilter = defineModel<ConversationKind | null>('kindFilter', { required: true })
const statusFilter = defineModel<ConversationStatusFilter>('statusFilter', { required: true })
const orderMode = defineModel<ConversationOrderMode>('orderMode', { required: true })
defineProps<{ loading: boolean; count: number; total: number; hideSearch?: boolean }>()
const emit = defineEmits<{ refresh: []; 'delete-all': [] }>()

const kindItems: Array<{ title: string; value: ConversationKind | null }> = [
  { title: '全部类型', value: null },
  ...API_TABS.map(kind => ({ title: kind, value: kind }))
]
const statusItems: Array<{ title: string; value: ConversationStatusFilter }> = [
  { title: '全部状态', value: 'all' },
  { title: '正在活跃', value: 'active' },
  { title: '已完成 / 空闲', value: 'idle' }
]
const orderItems: Array<{ title: string; value: ConversationOrderMode }> = [
  { title: '按创建时间', value: 'created' },
  { title: '按状态', value: 'status' }
]
</script>

<style scoped src="@/features/observability/styles/conversations.css"></style>
