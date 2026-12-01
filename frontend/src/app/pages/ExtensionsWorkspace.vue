<template>
  <div class="mx-auto max-w-360 space-y-6">
    <header class="flex flex-wrap items-center justify-between gap-4 border-b border-border pb-5"><div><h1 class="text-2xl font-semibold">拓展</h1><p class="mt-2 text-sm text-muted-foreground">技能、MCP 与插件的统一入口</p></div><WorkspaceTabs id="extensions" v-model="tab" label="拓展类型" :items="tabs" /></header>
    <div id="extensions-panel" role="tabpanel" :aria-labelledby="`extensions-${tab}-tab`" class="min-w-0">
      <SkillsView v-if="tab === 'skills'" />
      <McpView v-else-if="tab === 'mcp'" />
      <PluginsView v-else />
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import SkillsView from '@/features/extensions/skills/views/SkillsView.vue'
import McpView from '@/features/extensions/mcp/views/McpView.vue'
import PluginsView from '@/features/extensions/plugins/views/PluginsView.vue'
import WorkspaceTabs from '@/app/components/WorkspaceTabs.vue'
const route = useRoute(), router = useRouter()
const tabs = [{ title: 'Skills', value: 'skills' }, { title: 'MCP', value: 'mcp' }, { title: '插件', value: 'plugins' }]
const tab = computed({ get: () => ['skills', 'mcp', 'plugins'].includes(String(route.query.tab)) ? String(route.query.tab) : 'skills', set: value => { void router.replace({ query: { ...route.query, tab: value } }) } })
</script>
