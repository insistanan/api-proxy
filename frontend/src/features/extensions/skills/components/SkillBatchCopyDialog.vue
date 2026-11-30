<template>
  <AppDialog v-model="batchCopyDialog" title="复制到其他 Agent" size="sm" :busy="batchCopying">
    <div class="text-sm text-muted-foreground mb-4">
      将选中的 {{ selectedCount }} 个 Skill 复制到所选 Agent 目录；来源优先使用项目副本，同名目录会被完整替换。
    </div>
    <UiSelect
      v-model="batchCopyTargets"
      :items="writableLocations"
      item-title="agent"
      item-value="key"
      label="复制目标"
      variant="outlined"
      multiple
      chips
      :disabled="batchCopying"
    />
    <template #actions>
      <UiButton variant="text" :disabled="batchCopying" @click="batchCopyDialog = false">取消</UiButton>
      <UiButton color="primary" :loading="batchCopying" :disabled="batchCopying || batchCopyTargets.length === 0" @click="applyBatchCopy"
        >复制</UiButton
      >
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { batchCopyDialog, batchCopyTargets, batchCopying, selectedCount, writableLocations, applyBatchCopy } = catalog
</script>
