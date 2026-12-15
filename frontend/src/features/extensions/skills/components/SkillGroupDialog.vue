<template>
  <AppDialog
    v-model="groupDialog"
    title="设置分组"
    size="sm"
    :busy="groupSaving"
    :confirm="{ text: groupInput?.trim() ? '设置分组' : '清除分组' }"
    @confirm="applyBatchGroup"
  >
    <div class="text-sm text-muted-foreground mb-4">
      为选中的 {{ selectedCount }} 个 Skill 设置同一分组；留空表示清除分组。
    </div>
    <p class="mb-3 max-h-32 overflow-auto break-all text-sm">{{ [...selectedNames].join('、') }}</p>
    <UiSelect
      v-model="groupInput"
      :items="existingGroupOptions"
      item-title="title"
      item-value="value"
      label="分组（可输入新建）"
      searchable
      creatable
      clearable
      :disabled="groupSaving"
    />
  </AppDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { groupDialog, groupInput, groupSaving, groupOptions, selectedCount, selectedNames, applyBatchGroup } = catalog
// 对话框里只列已有分组，「全部分组」是筛选专用项，不作为可选值
const existingGroupOptions = computed(() => groupOptions.value.filter(option => option.value !== ''))
</script>
