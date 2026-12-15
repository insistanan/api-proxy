<template>
  <div class="agent-config-location" :class="{ 'text-warning': !path }">
    <UiIcon size="17" class="agent-config-location__icon">mdi-file-cog-outline</UiIcon>
    <span class="agent-config-location__label">{{ label }}</span>
    <code>{{ path || '路径不可用' }}</code>
    <UiButton v-if="path" variant="text" size="small" :aria-label="`复制${label}路径`" @click="copyPath(path)"
      >复制路径</UiButton
    >
    <slot></slot>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'
import UiIcon from '@/shared/ui/icon/Icon.vue'
defineProps<{
  label: string
  path?: string
}>()
const { copyText } = useClipboard()
const { showToast } = useToast()
async function copyPath(path: string) {
  const copied = await copyText(path)
  showToast(copied ? '路径已复制' : '复制失败，请检查剪贴板权限', copied ? 'success' : 'error')
}
</script>

<style scoped>
@reference "@/styles/index.css";

.agent-config-location {
  @apply flex flex-wrap items-center gap-x-2 gap-y-1 py-1;
}
.agent-config-location__icon {
  @apply text-primary;
}
.agent-config-location__label {
  @apply text-muted-foreground [font-size:0.8125rem] whitespace-nowrap;
}
.agent-config-location code {
  @apply [padding:2px_6px] rounded-badge text-foreground font-mono [font-size:0.75rem] [background:color-mix(in_srgb,_var(--primary)_7%,_transparent)] [word-break:break-all];
}
</style>
