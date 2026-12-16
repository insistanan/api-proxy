<template>
  <div class="flex items-center flex-wrap gap-2 mb-1">
    <span class="font-bold">{{ row.name }}</span>
    <UiBadge v-if="row.server" size="x-small" variant="outlined">{{ row.server.transport }}</UiBadge>
    <template v-if="row.discovery">
      <UiBadge size="x-small" color="info" variant="tonal">从应用发现</UiBadge>
      <UiBadge v-if="row.discovery.conflict" size="x-small" color="warning" variant="tonal">同名配置不同</UiBadge>
    </template>
    <template v-else>
      <UiBadge v-if="!row.server.agents.length" size="x-small" variant="outlined">未启用</UiBadge>
      <UiBadge v-if="drift" size="x-small" color="warning" variant="tonal">应用配置有差异</UiBadge>
    </template>
  </div>
  <code v-if="row.server" class="mcp-target" :title="row.target">{{ row.target }}</code>
  <div v-if="row.discovery" class="text-xs text-muted-foreground mt-1">
    来源：{{ sourceLabels(row.discovery.sources) }}
  </div>
  <div v-if="row.variants !== undefined" class="text-xs text-muted-foreground mt-1">
    <details>
      <summary>按应用保留启动方式</summary>
      <p class="break-all">{{ row.variants }}</p>
    </details>
  </div>
  <div v-if="row.discovery?.error" class="text-xs text-destructive mt-1">{{ row.discovery.error }}</div>
  <div v-if="row.discovery?.warning" class="text-xs text-warning mt-1">{{ row.discovery.warning }}</div>
</template>

<script setup lang="ts">
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import type { McpTableRow } from '@/features/extensions/mcp/utils/mcpTable'
import { sourceLabels } from '@/features/extensions/mcp/utils/mcpForm'
defineProps<{ row: McpTableRow; drift: boolean }>()
</script>

<style scoped>
@reference "@/styles/index.css";

.mcp-target {
  @apply block [max-width:min(660px,_48vw)] overflow-hidden text-ellipsis whitespace-nowrap [font-size:13px] [line-height:1.6];
}
@media (max-width: 600px) {
  .mcp-target {
    @apply max-w-65;
  }
}
</style>
