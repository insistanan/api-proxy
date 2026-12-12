<template>
  <AppDialog
    v-model="batchCopyDialog" title="复制到其他 Agent" size="sm" :busy="batchCopying"
    :confirm="{ text: '复制', disabled: batchCopyTargets.length === 0 }" @confirm="applyBatchCopy"
  >
    <div class="text-sm text-muted-foreground mb-4">
      将选中的 {{ selectedCount }} 个 Skill 复制到所选 Agent 目录；来源优先使用项目副本，同名目录会被完整替换。
    </div>
    <UiSelect
      v-model="batchCopyTargets"
      :items="writableLocations"
      item-title="agent"
      item-value="key"
      label="复制目标"
      multiple
      :disabled="batchCopying"
    />
    <ul class="mt-3 max-h-48 overflow-auto break-all text-sm">
      <li v-for="name in selectedNames" :key="name">
        {{ name }} · {{ batchSourceFor(name)?.agent || '没有可写来源' }}
        <template v-if="batchCopyTargets.length">
          → {{ writableLocations.filter(item => item.key !== batchSourceFor(name)?.locationKey && batchCopyTargets.includes(item.key)).map(item => item.agent).join('、') || '无其他目标' }}
        </template>
      </li>
    </ul>
  </AppDialog>
</template>

<script setup lang="ts">
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { batchCopyDialog, batchCopyTargets, batchCopying, selectedCount, selectedNames, batchSourceFor, writableLocations, applyBatchCopy } = catalog
</script>
