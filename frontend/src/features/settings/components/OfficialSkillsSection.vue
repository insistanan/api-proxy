<template>
  <section aria-labelledby="official-skills-heading">
    <h2 id="official-skills-heading" class="mb-5 text-lg font-bold">官方 Skill 设置</h2>
    <div class="space-y-8">
      <OfficialSettingsSection v-for="skill in skills" :key="skill.id" :editor="skill.editor" :title="skill.title" :saving="saving" />
    </div>
  </section>
</template>

<script setup lang="ts">
import OfficialSettingsSection from '@/features/settings/components/OfficialSettingsSection.vue'
import type { useOfficialSettings } from '@/features/settings/composables/useOfficialSettings'
import type { OfficialSkill } from '@/features/settings/officialSkills'

defineProps<{
  skills: Array<OfficialSkill & { editor: ReturnType<typeof useOfficialSettings> }>
  saving: boolean
}>()
</script>
