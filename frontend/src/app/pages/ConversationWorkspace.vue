<template>
  <div class="space-y-4">
    <UiTabs v-model="tab" aria-label="对话来源"><UiButton v-for="item in tabs" :key="item.value" role="tab" :value="item.value">{{ item.title }}</UiButton></UiTabs>
    <ConversationsView v-if="tab === 'gateway'" />
    <LocalHistoryPanel v-else :agent="localAgent" />
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocalAgent } from '@/types/agent-history'
import ConversationsView from '@/features/observability/views/ConversationsView.vue'
import LocalHistoryPanel from '@/features/observability/components/local-history/LocalHistoryPanel.vue'
import UiTabs from '@/shared/ui/navigation/Tabs.vue'
import UiButton from '@/shared/ui/button/Button.vue'
const route = useRoute(), router = useRouter()
const tabs = [{ title: '网关对话', value: 'gateway' }, { title: 'Claude Code', value: 'claude' }, { title: 'GPT / Codex', value: 'codex' }, { title: 'OpenCode', value: 'opencode' }, { title: 'pi', value: 'pi' }, { title: 'DSH', value: 'dsh' }]
const tab = computed({ get: () => tabs.some(item => item.value === route.query.tab) ? String(route.query.tab) : 'gateway', set: value => { void router.replace({ query: { ...route.query, tab: value } }) } })
const localAgent = computed(() => tab.value as LocalAgent)
</script>
