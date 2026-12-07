<template>
  <section class="filters panel-surface" aria-label="拦截记录筛选">
    <UiSelect v-model="apiType" :items="apiTypeItems" label="API 类型" density="compact" hide-details />
    <UiSelect v-model="blockType" :items="blockTypeItems" label="拦截类型" density="compact" hide-details />
    <UiSelect
      v-model="category"
      :items="categoryItems"
      label="类别"
      density="compact"
      hide-details
      :disabled="Boolean(blockType)"
    />
    <UiInput v-model="fromTime" type="datetime-local" label="开始时间" density="compact" hide-details />
    <UiInput v-model="toTime" type="datetime-local" label="结束时间" density="compact" hide-details />
    <div class="filters-tail">
      <UiSwitch
        v-model="activeOnly"
        label="仅活跃会话"
        density="compact"
        hide-details
        color="primary"
        class="filter-switch"
      />
      <UiButton
        variant="outlined"
        size="small"
        prepend-icon="mdi-filter-remove-outline"
        class="filter-action"
        :disabled="!hasFilters"
        @click="emit('reset')"
      >
        重置筛选
      </UiButton>
    </div>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import type { BlockedLogType, ContentSafetyAPIType } from '@/types'

const apiType = defineModel<ContentSafetyAPIType | ''>('apiType', { required: true })
const blockType = defineModel<BlockedLogType | ''>('blockType', { required: true })
const category = defineModel<'dangerous_cmd' | ''>('category', { required: true })
const activeOnly = defineModel<boolean>('activeOnly', { required: true })
const fromTime = defineModel<string>('fromTime', { required: true })
const toTime = defineModel<string>('toTime', { required: true })
defineProps<{ hasFilters: boolean }>()
const emit = defineEmits<{ apply: []; reset: [] }>()

const apiTypeItems: Array<{ title: string; value: ContentSafetyAPIType | '' }> = [
  { title: '全部入口', value: '' },
  { title: 'Messages', value: 'messages' },
  { title: 'Responses', value: 'responses' },
  { title: 'Chat', value: 'chat' },
  { title: 'Gemini', value: 'gemini' }
]

const blockTypeItems: Array<{ title: string; value: BlockedLogType | '' }> = [
  { title: '全部类型', value: '' },
  { title: '敏感词', value: 'sensitive_word' },
  { title: '个人信息', value: 'sensitive_info' },
  { title: '凭据', value: 'credential' },
  { title: '危险命令', value: 'dangerous_cmd' },
  { title: '危险命令（AI 闸门拦截）', value: 'dangerous_cmd_ai' },
  { title: '危险命令（AI 闸门放行）', value: 'dangerous_cmd_allow' },
  { title: '工具语义观察（历史）', value: 'semantic_observe' },
  { title: '白名单放行', value: 'whitelist' },
  { title: '放行字面量', value: 'allowlist' },
  { title: '自定义规则脱敏', value: 'custom_rule' },
  { title: '还原未命中', value: 'restore_miss' }
]

const categoryItems: Array<{ title: string; value: 'dangerous_cmd' | '' }> = [
  { title: '全部类别', value: '' },
  { title: '危险命令相关', value: 'dangerous_cmd' }
]
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
