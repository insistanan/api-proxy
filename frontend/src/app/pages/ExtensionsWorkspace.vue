<template>
  <div class="space-y-4">
    <UiTabs v-model="tab" aria-label="Skills 与扩展"><UiButton role="tab" value="skills">Skills</UiButton><UiButton role="tab" value="mcp">MCP</UiButton><UiButton role="tab" value="plugins">插件</UiButton></UiTabs>
    <SkillsView v-if="tab === 'skills'" />
    <McpView v-else-if="tab === 'mcp'" />
    <PluginsView v-else />
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import SkillsView from '@/features/extensions/skills/views/SkillsView.vue'
import McpView from '@/features/extensions/mcp/views/McpView.vue'
import PluginsView from '@/features/extensions/plugins/views/PluginsView.vue'
import UiTabs from '@/shared/ui/navigation/Tabs.vue'
import UiButton from '@/shared/ui/button/Button.vue'
const route = useRoute(), router = useRouter()
const tab = computed({ get: () => ['skills', 'mcp', 'plugins'].includes(String(route.query.tab)) ? String(route.query.tab) : 'skills', set: value => { void router.replace({ query: { ...route.query, tab: value } }) } })
</script>
