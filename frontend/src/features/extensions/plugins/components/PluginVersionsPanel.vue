<template>
  <section class="space-y-3 rounded-card border border-border p-4" aria-live="polite">
    <div class="flex items-center gap-3">
      <strong class="flex-1">{{ versionTarget.name }} · 检查更新</strong
      ><UiButton size="small" variant="text" @click="emit('close')">关闭</UiButton>
    </div>
    <p v-if="versionLoading" class="text-sm text-muted-foreground">正在由原生管理器检查版本与兼容性…</p>
    <p v-if="versions?.status === 'refused'" class="text-sm text-destructive">{{ versions.reason }}</p>
    <p v-if="versions?.status === 'listed' && !versions.versions.length" class="text-sm text-muted-foreground">
      原生管理器没有列出更新版本。
    </p>
    <div
      v-for="version in versions?.versions"
      :key="version.version"
      class="flex flex-wrap items-center gap-3 border-t border-border pt-3 text-sm"
    >
      <div class="min-w-0 flex-1">
        <strong>{{ version.version }}</strong><span v-if="version.prerelease" class="ml-2 text-xs text-warning"
          >预发布</span
        ><span v-if="version.publishedAt" class="ml-2 text-xs text-muted-foreground">{{
          formatShortDateTime(version.publishedAt)
        }}</span>
        <p v-if="version.incompatible" class="mt-1 break-words text-destructive">
          与 DSH {{ version.incompatible.runtimeVersion }} 不兼容：{{
            requirementText(version.incompatible.requirements)
          }}
        </p>
        <p v-if="!version.bundle" class="mt-1 text-destructive">目标版本未声明 DSH 组合包</p>
        <p v-if="version.deprecated" class="mt-1 text-warning">已弃用：{{ version.deprecated }}</p>
      </div>
      <UiButton
        size="small"
        variant="tonal"
        :disabled="changesBlocked || !version.bundle || Boolean(version.incompatible)"
        @click="emit('update', version.version)"
        >更新到此版本</UiButton
      >
    </div>
    <p v-if="versions?.omitted" class="text-xs text-muted-foreground">原生列表另省略 {{ versions.omitted }} 个版本。</p>
  </section>
</template>

<script setup lang="ts">
import { formatShortDateTime } from '@/shared/utils/datetime'
import UiButton from '@/shared/ui/button/Button.vue'
import type { PluginEntry, PluginVersions } from '@/types/agent-plugins'
defineProps<{
  versionTarget: PluginEntry
  versions?: PluginVersions
  versionLoading: boolean
  changesBlocked: boolean
}>()
const emit = defineEmits<{ close: []; update: [version: string] }>()

function requirementText(requirements: Record<string, string>) {
  return Object.entries(requirements)
    .map(([name, range]) => `${name} ${range}`)
    .join('；')
}
</script>
