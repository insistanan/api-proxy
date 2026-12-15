<template>
  <ResourceToolbar
    label="筛选 Skills"
    class="mb-3"
    :filtered="!!(query || agentFilter || groupFilter || aiSelectedIds)"
    @reset="reset"
  >
    <template #search>
      <slot></slot>
    </template>
    <template #filters>
      <label class="flex items-center gap-1.5 py-2 text-sm"
        ><input v-model="mergeCopies" type="checkbox" class="accent-primary" />合并同名技能</label
      >
      <UiSelect
        v-model="agentFilter"
        class="min-w-0 flex-[1_1_9rem]"
        density="compact"
        :items="agentOptions"
        label="来源"
      />
      <UiSelect
        v-model="groupFilter"
        class="min-w-0 flex-[1_1_9rem]"
        density="compact"
        :items="groupOptions"
        label="分组"
      />
    </template>
    <template #batch>
      <div
        v-if="selectedCount > 0"
        class="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-2"
      >
        <span class="text-sm text-muted-foreground" role="status"
          >跨页已选 {{ selectedCount }} 个名称（含同名副本）</span
        >
        <div class="flex flex-wrap items-center gap-1">
          <UiButton size="small" variant="tonal" prepend-icon="mdi-account-group-outline" @click="openBatchGroup"
            >设置分组</UiButton
          >
          <TooltipButton
            text="复制到其他 Agent"
            icon="mdi-content-copy"
            :disabled="batchRunning || translationInProgress"
            :aria-label="`复制 ${selectedCount} 个 Skill 到其他 Agent`"
            @click="openBatchCopy"
          />
          <TooltipButton
            text="批量翻译选中技能"
            icon="mdi-translate"
            color="primary"
            :disabled="batchRunning || batchStarting || translationInProgress"
            :aria-label="`批量翻译 ${selectedCount} 个选中的 Skill`"
            @click="translateSelected"
          />
          <span class="mx-1 h-4 w-px bg-border/80" aria-hidden="true"></span>
          <TooltipButton
            text="删除选中技能的全部副本"
            variant="tonal"
            icon="mdi-delete"
            color="error"
            :disabled="batchRunning || translationInProgress"
            :aria-label="`删除 ${selectedCount} 个选中的 Skill`"
            @click="openBatchDelete"
          />
          <UiButton size="small" variant="outlined" @click="clearSelection">取消选择</UiButton>
        </div>
      </div>
    </template>
  </ResourceToolbar>
</template>

<script setup lang="ts">
import UiSelect from '@/shared/ui/select/Select.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import ResourceToolbar from '@/shared/components/layout/ResourceToolbar.vue'
import {
  batchRunning,
  batchStarting,
  translationInProgress
} from '@/features/extensions/skills/composables/translationBatch'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog, batch } = useSkillsPage()
const {
  searchSession,
  mergeCopies,
  aiSelectedIds,
  query,
  agentFilter,
  groupFilter,
  agentOptions,
  groupOptions,
  selectedCount,
  selectedNames,
  clearSelection,
  openBatchGroup,
  openBatchCopy,
  openBatchDelete
} = catalog
const translateSelected = () => batch.openBatchTranslation([...selectedNames.value])
function reset() {
  searchSession.value++
  aiSelectedIds.value = null
  query.value = ''
  agentFilter.value = ''
  groupFilter.value = ''
}
</script>
