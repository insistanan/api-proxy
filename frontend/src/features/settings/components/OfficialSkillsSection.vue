<template>
  <section aria-labelledby="official-skills-heading">
    <h2 id="official-skills-heading" class="mb-5 text-lg font-bold">内置 Skill 设置</h2>
    <div class="space-y-6 divide-y divide-border">
      <OfficialSettingsSection
        v-for="skill in skills"
        :key="skill.id"
        :editor="skill.editor"
        :title="skill.title"
        :saving="saving"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
import { onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import OfficialSettingsSection from '@/features/settings/components/OfficialSettingsSection.vue'
import type { useOfficialSettings } from '@/features/settings/composables/useOfficialSettings'
import type { OfficialSkill } from '@/features/settings/officialSkills'

const props = defineProps<{
  skills: Array<OfficialSkill & { editor: ReturnType<typeof useOfficialSettings> }>
  saving: boolean
}>()

const route = useRoute()
let positioned = ''
function positionSkill() {
  if (!route.hash || positioned === route.hash || props.skills.some(skill => skill.editor.loading.value)) return
  const skill = props.skills.find(item => route.hash === `#official-${item.id}-heading`)
  if (!skill) return
  const heading = document.getElementById(route.hash.slice(1))
  if (!heading) return
  heading.focus({ preventScroll: true })
  heading.scrollIntoView({ block: 'start' })
  positioned = route.hash
}
onMounted(positionSkill)
watch(
  () => route.hash,
  () => {
    positioned = ''
    positionSkill()
  },
  { flush: 'post' }
)
watch(() => props.skills.some(skill => skill.editor.loading.value), positionSkill, { flush: 'post' })
</script>
