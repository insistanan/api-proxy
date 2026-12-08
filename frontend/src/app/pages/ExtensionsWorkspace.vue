<template>
  <div class="w-full space-y-5">
    <header class="page-sticky-header flex flex-wrap items-center justify-between gap-4"><div><h1 class="text-2xl font-semibold tracking-tight">拓展</h1><p class="mt-1.5 text-[13px] text-muted-foreground">技能、MCP、插件与提示词的统一入口</p></div><WorkspaceTabs id="extensions" v-model="tab" label="拓展类型" :items="tabs" /></header>
    <div id="extensions-panel" role="tabpanel" :aria-labelledby="`extensions-${tab}-tab`" class="min-w-0">
      <SkillsView v-if="tab === 'skills'" embedded />
      <McpView v-else-if="tab === 'mcp'" embedded />
      <PluginsView v-else-if="tab === 'plugins'" embedded />
      <PromptsView v-else-if="tab === 'prompts'" />
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import SkillsView from '@/features/extensions/skills/views/SkillsView.vue'
import McpView from '@/features/extensions/mcp/views/McpView.vue'
import PluginsView from '@/features/extensions/plugins/views/PluginsView.vue'
import PromptsView from '@/features/extensions/prompts/views/PromptsView.vue'
import WorkspaceTabs from '@/app/components/WorkspaceTabs.vue'
const route = useRoute(), router = useRouter()
const tabs = [{ title: 'Skills', value: 'skills' }, { title: 'MCP', value: 'mcp' }, { title: '插件', value: 'plugins' }, { title: '提示词', value: 'prompts' }]
const tab = computed({ get: () => tabs.some(item => item.value === String(route.query.tab)) ? String(route.query.tab) : 'skills', set: value => { void router.replace({ query: { ...route.query, tab: value } }) } })
</script>
