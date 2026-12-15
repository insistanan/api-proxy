<template>
  <DisclosureSection
    v-model="sourcesExpanded"
    title="来源与安装位置"
    :count="locations.length"
    icon="mdi-folder-open"
    class="mb-4"
  >
    <div class="locations-strip">
      <div class="locations-heading">
        <div>
          <div class="text-xs text-muted-foreground">
            {{ locations.filter(location => location.exists).length }} 个目录可用 · 选择目录筛选来源
          </div>
        </div>
        <UiButton
          v-if="agentFilter"
          variant="text"
          size="small"
          prepend-icon="mdi-filter-remove-outline"
          @click="agentFilter = ''"
          >清除来源筛选</UiButton
        >
      </div>
      <div class="location-grid">
        <div
          v-for="location in locations"
          :key="location.key"
          :class="['location-card', { 'location-card--active': agentFilter === location.key }]"
        >
          <button
            type="button"
            class="location-filter"
            :aria-pressed="agentFilter === location.key"
            :aria-label="`筛选 ${sourceName(location.agent)} 来源`"
            @click="filterByAgent(location.key)"
          >
            <UiIcon icon="mdi-folder-open" size="small" />
            <span class="location-name">{{ sourceName(location.agent) }}</span>
            <UiBadge
              size="x-small"
              label
              :color="location.exists ? (location.readOnly ? 'info' : 'success') : 'secondary'"
            >
              {{
                location.error ? '读取失败' : location.exists ? (location.readOnly ? '只读' : '可安装') : '目录不存在'
              }}
            </UiBadge>
          </button>
          <p v-if="location.error" class="px-3 pb-2 break-words text-xs text-destructive">{{ location.error }}</p>
          <TooltipButton
            text="复制目录路径"
            class="location-path-button"
            icon="mdi-folder-marker-outline"
            size="x-small"
            :disabled="!location.path"
            :aria-label="`复制 ${sourceName(location.agent)} 目录路径`"
            @click="copySkillPath(location.path)"
          />
        </div>
      </div>
    </div>
  </DisclosureSection>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import DisclosureSection from '@/shared/components/layout/DisclosureSection.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import { sourceName } from '@/features/extensions/skills/composables/skillsCatalog'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { locations, agentFilter, filterByAgent, copySkillPath } = catalog
const sourcesExpanded = ref(false)
</script>

<style scoped>
@reference "@/styles/index.css";

.locations-strip {
  @apply min-w-0;
}
.locations-heading {
  @apply flex items-center justify-between gap-3 mb-3;
}
.location-grid {
  @apply grid gap-2 [grid-template-columns:repeat(auto-fill,_minmax(min(100%,_240px),_1fr))];
}
.location-card {
  @apply relative min-w-0 min-h-12 rounded-control [border:1px_solid_color-mix(in_srgb,_var(--outline)_22%,_transparent)] [background:color-mix(in_srgb,_var(--foreground)_2.5%,_transparent)] transition-colors;
}
.location-card:hover {
  @apply [background:color-mix(in_srgb,_var(--primary)_5%,_transparent)];
}
.location-card--active {
  @apply [border-color:var(--primary)] [background:color-mix(in_srgb,_var(--primary)_7%,_transparent)];
}
.location-filter {
  @apply relative w-full min-h-12 flex items-center gap-2 rounded-control pl-3 pr-9 text-left text-xs;
}
.location-name {
  @apply min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap font-medium;
}
.location-path-button {
  @apply absolute right-1 top-1/2 z-1 -translate-y-1/2;
}
@media (max-width: 600px) {
  .locations-heading {
    @apply items-start;
  }
}
</style>
