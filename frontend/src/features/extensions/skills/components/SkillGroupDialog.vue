<template>
  <AppDialog v-model="groupDialog" title="设置分组" size="sm" :busy="groupSaving">
    <div class="text-sm text-muted-foreground mb-4">为选中的 {{ selectedCount }} 个 Skill 设置同一分组；留空表示清除分组。</div>
    <UiSelect
      v-model="groupInput"
      :items="existingGroupOptions"
      item-title="title"
      item-value="value"
      label="分组（可输入新建）"
      variant="outlined"
      searchable
      creatable
      clearable
      :disabled="groupSaving"
    />
    <template #actions>
      <UiButton variant="text" :disabled="groupSaving" @click="groupDialog = false">取消</UiButton>
      <UiButton color="primary" :loading="groupSaving" :disabled="groupSaving" @click="applyBatchGroup">保存</UiButton>
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { groupDialog, groupInput, groupSaving, groupOptions, selectedCount, applyBatchGroup } = catalog
// 对话框里只列已有分组，「全部分组」是筛选专用项，不作为可选值
const existingGroupOptions = computed(() => groupOptions.value.filter(option => option.value !== ''))
</script>
