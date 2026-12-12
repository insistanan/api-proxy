<template>
  <AppDialog
    v-model="copyDialog" title="复制 Skill 到其他 Agent" size="md" :busy="copying"
    :confirm="{ text: '复制', disabled: copyTargets.length === 0 }" @confirm="copySelected"
  >
    <div class="text-sm mb-4">
      来源：<strong>{{ selectedSkill?.name }}</strong
      >（{{ selectedSkill ? sourceName(selectedSkill.agent) : '' }}）
    </div>
    <UiSelect
      v-model="copyTargets"
      :items="copyTargetLocations"
      item-title="agent"
      item-value="key"
      label="复制目标"
      multiple
      :disabled="copying"
    />
    <ul class="my-3 max-h-32 overflow-auto break-all text-sm">
      <li v-for="location in copyTargetLocations.filter(item => copyTargets.includes(item.key))" :key="location.key">
        {{ location.agent }} · {{ location.path }}
        <span v-if="skills.some(item => item.name === selectedSkill?.name && item.locationKey === location.key)" class="text-warning">替换同名副本</span>
      </li>
    </ul>
    <UiAlert type="warning"
      >将复制 SKILL.md 以及 references、scripts 等附属文件。同名 Skill
      会覆盖目标用户目录；内置和插件来源不可作为复制源或目标。</UiAlert
    >
  </AppDialog>
</template>

<script setup lang="ts">
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { sourceName } from '@/features/extensions/skills/composables/skillsCatalog'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { copyDialog, skills, selectedSkill, copyTargets, copyTargetLocations, copying, copySelected } = catalog
</script>
