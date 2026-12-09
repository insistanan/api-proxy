<template>
  <div class="skills-filter-bar panel-surface grid grid-cols-12 gap-3 mb-3">
    <div class="min-w-0 col-span-12 md:col-span-6">
      <UiInput
        v-model.trim="query"
        density="compact"
        variant="outlined"
        prepend-inner-icon="mdi-magnify"
        placeholder="搜索中英文名称、描述或来源"
        hide-details
        clearable
      />
    </div>
    <div class="min-w-0 col-span-12 md:col-span-3">
      <UiSelect
        v-model="agentFilter"
        :items="agentOptions"
        item-title="title"
        item-value="value"
        label="来源"
        density="compact"
        variant="outlined"
        hide-details
      />
    </div>
    <div class="min-w-0 col-span-12 md:col-span-3">
      <UiSelect
        v-model="groupFilter"
        :items="groupOptions"
        item-title="title"
        item-value="value"
        label="分组"
        density="compact"
        variant="outlined"
        hide-details
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { query, agentFilter, groupFilter, agentOptions, groupOptions } = catalog
</script>

<style scoped>
@reference "@/styles/index.css";

.skills-filter-bar { @apply [padding:12px_20px]; }
@media (max-width: 600px) { .skills-filter-bar { @apply p-3.5; } }
</style>
