<template>
  <div class="skills-filter-bar panel-surface grid grid-cols-12 gap-3 mb-3">
    <UiInput
v-model.trim="query"
      class="min-w-0 col-span-12 md:col-span-6"
      density="compact"
      prepend-inner-icon="mdi-magnify"
      placeholder="搜索中英文名称、描述或来源"
      hide-details
      clearable
    />
    <UiSelect
v-model="agentFilter"
      class="min-w-0 col-span-12 md:col-span-3"
      :items="agentOptions"
      item-title="title"
      item-value="value"
      label="来源"
    />
    <UiSelect
v-model="groupFilter"
      class="min-w-0 col-span-12 md:col-span-3"
      :items="groupOptions"
      item-title="title"
      item-value="value"
      label="分组"
    />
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
