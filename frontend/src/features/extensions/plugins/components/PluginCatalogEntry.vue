<template>
  <article class="flex flex-wrap items-center gap-4 border-b border-border px-4 py-4 last:border-0">
    <div class="min-w-0 flex-1">
      <div class="flex flex-wrap items-center gap-2">
        <strong class="break-all">{{ entry.name || entry.id }}</strong>
        <UiBadge v-if="entry.distribution === 'bundled'" size="x-small" color="info">客户端捆绑</UiBadge>
        <UiBadge v-else-if="entry.distribution === 'runtime'" size="x-small">OpenAI 运行时</UiBadge>
        <span v-if="entry.version" class="font-mono text-xs text-muted-foreground">{{ entry.version }}</span>
        <span v-if="entry.scope" class="text-xs text-muted-foreground">{{ scopeLabel(entry.scope) }}</span>
        <span
          v-if="entry.installed && (agent !== 'opencode' || entry.manageable)"
          class="text-xs"
          :class="entry.enabled ? 'text-success' : 'text-muted-foreground'"
          >{{ entry.enabled ? '已选中加载' : '未选中加载' }}</span
        >
      </div>
      <p v-if="entry.description" class="mt-1 line-clamp-2 text-sm text-muted-foreground">
        {{ entry.description }}
      </p>
      <p v-if="entry.marketplace" class="mt-1 truncate text-xs text-muted-foreground">{{ entry.marketplace }}</p>
      <p v-if="entry.reason" class="mt-1 text-xs text-muted-foreground">{{ entry.reason }}</p>
      <details v-if="runtimeMode && runtimeEntries.length" class="mt-2 text-xs">
        <summary class="cursor-pointer">实际加载状态 · {{ runtimeEntries.length }} 个组件</summary>
        <div v-for="component in runtimeEntries" :key="component.entryId" class="mt-2 break-all">
          <span
            :class="
              component.fiberPhase === 'failed'
                ? 'text-destructive'
                : component.fiberPhase === 'active'
                  ? 'text-success'
                  : 'text-muted-foreground'
            "
            >{{ phaseName(component.fiberPhase) }}</span
          >
          · {{ component.moduleName }}
          <p v-if="component.diagnostic" class="mt-1 whitespace-pre-wrap text-destructive">
            {{ component.diagnostic }}
          </p>
        </div>
      </details>
      <p v-else-if="runtimeMode && entry.installed" class="mt-1 text-xs text-muted-foreground">
        原生 Loader 未提供此组合包的可关联运行条目
      </p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <template v-if="installedTab">
        <UiButton
          v-if="entry.manageable"
          size="small"
          variant="tonal"
          :disabled="changesBlocked"
          @click="emit('operate', 'toggle', entry)"
          >{{ entry.enabled ? '停用' : '启用' }}</UiButton
        >
        <UiButton
          v-if="entry.updateable"
          size="small"
          variant="text"
          :disabled="changesBlocked"
          @click="runtimeMode ? emit('checkVersions', entry) : emit('operate', 'update', entry)"
          >{{ runtimeMode ? '检查更新' : '更新' }}</UiButton
        >
        <UiButton
          v-if="entry.removable && entry.distribution !== 'bundled'"
          size="small"
          variant="text"
          color="error"
          :disabled="changesBlocked"
          @click="emit('operate', 'remove', entry)"
          >移除</UiButton
        >
      </template>
      <UiButton
        v-else
        size="small"
        variant="tonal"
        :disabled="changesBlocked || !discoverReady || !entry.installable || installed"
        @click="emit('operate', 'install', entry)"
        >{{ installLabel }}</UiButton
      >
    </div>
  </article>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import { computed } from 'vue'
import type { PluginAgent, PluginEntry, PluginListing } from '@/types/agent-plugins'

const props = defineProps<{
  entry: PluginEntry
  agent: PluginAgent
  listing?: PluginListing
  runtimeMode: boolean
  installedTab: boolean
  installed: boolean
  changesBlocked: boolean
  discoverReady: boolean
}>()
const emit = defineEmits<{
  checkVersions: [entry: PluginEntry]
  operate: [operation: 'install' | 'toggle' | 'update' | 'remove', entry: PluginEntry]
}>()
const installLabel = computed(() => {
  const { agent, installed, entry, listing } = props
  if (installed) return agent === 'opencode' ? '已配置' : '已安装'
  if (agent === 'opencode') return '添加'
  if (entry.distribution === 'bundled') return '客户端管理'
  if (!entry.installable) return '不可安装'
  return agent === 'dsh' && listing?.installed.some(item => item.name === entry.name) ? '安装此版本' : '安装'
})

function scopeLabel(scope: string) {
  const labels: Record<string, string> = { user: '用户级', project: '项目级', local: '本项目本机', managed: '组织管理' }
  return labels[scope] ?? scope
}

const runtimeEntries = computed(() => {
  const ids = new Set(
    props.listing?.runtime?.bundles
      .find(bundle => bundle.name === props.entry.name)
      ?.rows.map(row => row.entryId)
      .filter(Boolean)
  )
  return props.listing?.runtime?.entries.filter(component => ids.has(component.entryId)) ?? []
})

function phaseName(phase: string | null) {
  const names: Record<string, string> = {
    pending: '等待中',
    loading: '加载中',
    active: '运行中',
    failed: '加载失败',
    unloading: '卸载中'
  }
  return phase ? (names[phase] ?? phase) : '未运行'
}
</script>
