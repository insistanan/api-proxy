<template>
  <div class="panel-surface grid grid-cols-12 gap-4 mb-4 p-4">
    <div class="min-w-0 col-span-12 md:col-span-6">
      <UiInput
        v-model.trim="query"
        density="comfortable"
        variant="outlined"
        prepend-inner-icon="mdi-magnify"
        label="搜索中英文名称、描述或来源"
        hide-details
      />
    </div>
    <div class="min-w-0 col-span-12 md:col-span-3">
      <UiSelect
        v-model="agentFilter"
        :items="agentOptions"
        item-title="title"
        item-value="value"
        label="来源"
        density="comfortable"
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
        density="comfortable"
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
