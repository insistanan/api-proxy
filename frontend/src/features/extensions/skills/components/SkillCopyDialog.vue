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
const { copyDialog, selectedSkill, copyTargets, copyTargetLocations, copying, copySelected } = catalog
</script>
