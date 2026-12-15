<template>
  <AppDialog
    v-model="copyDialog"
    :title="copySource ? '复制 Skill 到其他 Agent' : '复制到其他 Agent'"
    :size="copySource ? 'md' : 'sm'"
    :busy="copying"
    :confirm="{ text: '复制', disabled: copyTargets.length === 0 }"
    @confirm="copySkills"
  >
    <div v-if="copySource" class="text-sm mb-4">
      来源：<strong>{{ copySource.name }}</strong
      >（{{ sourceName(copySource.agent) }}）
    </div>
    <div v-else class="text-sm text-muted-foreground mb-4">
      将选中的 {{ selectedCount }} 个 Skill 复制到所选 Agent 目录；来源优先使用项目副本，同名目录会被完整替换。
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
    <ul v-if="copySource" class="my-3 max-h-32 overflow-auto break-all text-sm">
      <li v-for="location in copyTargetLocations.filter(item => copyTargets.includes(item.key))" :key="location.key">
        {{ location.agent }} · {{ location.path }}
        <span
          v-if="skills.some(item => item.name === copySource?.name && item.locationKey === location.key)"
          class="text-warning"
          >替换同名副本</span
        >
      </li>
    </ul>
    <ul v-else class="mt-3 max-h-48 overflow-auto break-all text-sm">
      <li v-for="name in selectedNames" :key="name">
        {{ name }} · {{ batchSourceFor(name)?.agent || '没有可写来源' }}
        <template v-if="copyTargets.length">
          →
          {{
            copyTargetLocations
              .filter(item => item.key !== batchSourceFor(name)?.locationKey && copyTargets.includes(item.key))
              .map(item => item.agent)
              .join('、') || '无其他目标'
          }}
        </template>
      </li>
    </ul>
    <UiAlert v-if="copySource" type="warning"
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
const {
  copyDialog,
  skills,
  copySource,
  copyTargets,
  copyTargetLocations,
  copying,
  copySkills,
  selectedCount,
  selectedNames,
  batchSourceFor
} = catalog
</script>
