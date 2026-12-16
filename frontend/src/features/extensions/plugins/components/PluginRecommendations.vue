<template>
  <section class="space-y-3" aria-labelledby="plugin-recommendations-heading">
    <div>
      <h3 id="plugin-recommendations-heading" class="font-semibold">推荐插件</h3>
      <p class="mt-1 text-sm text-muted-foreground">按用途挑选；能否安装以当前客户端目录为准。</p>
    </div>
    <ul class="grid border-y border-border md:grid-cols-3 md:divide-x md:divide-border">
      <li
        v-for="{ pick, installed, available } in recommendations"
        :key="pick.name"
        class="flex min-w-0 flex-col items-start gap-2 border-b border-border px-3 py-4 last:border-b-0 md:border-b-0"
      >
        <span class="text-xs text-muted-foreground">{{ pick.category }}</span>
        <strong class="break-all">{{ pick.name }}</strong>
        <p class="flex-1 text-sm text-muted-foreground">{{ pick.description }}</p>
        <UiBadge v-if="installed?.scope === 'user'" size="x-small" color="success">已安装</UiBadge>
        <UiButton
          v-else-if="available?.installable"
          size="small"
          variant="tonal"
          :disabled="changesBlocked || !discoverReady"
          @click="available && emit('install', available)"
          >安装</UiButton
        >
        <UiBadge v-else-if="installed" size="x-small">已在其他范围安装</UiBadge>
        <UiButton
          v-else-if="agent === 'pi' && discoverReady"
          size="small"
          variant="text"
          :disabled="changesBlocked"
          @click="emit('search', pick.name)"
          >在 npm 中查找</UiButton
        >
        <UiButton v-else size="small" variant="text" :href="pick.href" target="_blank" rel="noreferrer"
          >查看来源</UiButton
        >
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import type { PluginAgent, PluginEntry } from '@/types/agent-plugins'
import type { PluginRecommendation } from '@/features/extensions/plugins/composables/usePluginCatalog'

defineProps<{
  recommendations: PluginRecommendation[]
  agent: PluginAgent
  changesBlocked: boolean
  discoverReady: boolean
}>()
const emit = defineEmits<{ install: [entry: PluginEntry]; search: [name: string] }>()
</script>
