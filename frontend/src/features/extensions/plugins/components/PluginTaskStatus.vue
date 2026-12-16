<template>
  <section class="rounded-card border border-border p-4 text-sm" aria-live="polite">
    <div class="flex flex-wrap items-center gap-3">
      <strong
        >{{ operationLabel(task.operation) }} ·
        {{
          task.state === 'running'
            ? '进行中'
            : task.state === 'complete'
              ? '已完成'
              : task.state === 'cancelled'
                ? '已取消'
                : '失败'
        }}</strong
      ><span v-if="task.profile">profile: {{ task.profile }}</span
      ><span class="text-xs text-muted-foreground">{{ formatShortDateTime(task.started) }}</span
      ><UiButton v-if="task.state === 'running'" size="small" variant="text" @click="emit('cancel')"
        >停止此任务</UiButton
      >
    </div>
    <p v-if="task.message" class="mt-2 whitespace-pre-wrap break-words">{{ task.message }}</p>
    <p v-if="task.runtime" class="mt-2 text-xs text-muted-foreground">操作目标：运行实例（profile 未核实）</p>
    <p v-if="task.nativeRequestId" class="mt-2 break-all text-xs text-muted-foreground">
      原生安装请求：{{ task.nativeRequestId }}
    </p>
    <p v-if="task.error" class="mt-2 whitespace-pre-wrap break-words text-destructive">{{ task.error }}</p>
    <p
      v-if="(task.state === 'failed' || task.state === 'cancelled') && task.committed"
      class="mt-2 text-muted-foreground"
    >
      操作可能已改变原生状态；请刷新核对，失败不会自动重试。
    </p>
  </section>
</template>

<script setup lang="ts">
import { formatShortDateTime } from '@/shared/utils/datetime'
import UiButton from '@/shared/ui/button/Button.vue'
import type { PluginTask } from '@/types/agent-plugins'
defineProps<{ task: PluginTask }>()
const emit = defineEmits<{ cancel: [] }>()

function operationLabel(operation: string) {
  const labels: Record<string, string> = {
    add: '添加插件',
    install: '安装插件',
    update: '更新插件',
    remove: '移除插件',
    toggle: '切换插件状态',
    repair: '修复依赖',
    'market-add': '添加市场源',
    'market-remove': '移除市场源',
    'market-refresh': '刷新市场源'
  }
  return labels[operation] ?? operation
}
</script>
