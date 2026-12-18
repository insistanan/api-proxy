<template>
  <UiAlert
    v-if="saveResults"
    :type="saveResultsAllOk ? 'success' : 'warning'"
    class="mb-5"
    closable
    @click:close="saveResults = null"
  >
    <div class="font-medium mb-1">
      {{ saveResultsAllOk ? '列表已保存，各智能体配置已更新' : '列表已保存，但以下智能体配置文件未更新' }}
    </div>
    <div v-for="result in saveResults" :key="result.key" class="flex flex-wrap items-center gap-1 text-sm">
      {{ result.name }}：{{
        result.ok
          ? '已写入'
          : `${result.committed ? '已写入但后续同步失败' : '未更新'}（${result.error || '未能获取具体原因'}）`
      }}
      <TooltipButton
        v-if="result.path"
        :text="`复制 ${result.name} 配置路径`"
        icon="mdi-folder-marker-outline"
        size="x-small"
        :aria-label="`复制 ${result.name} 配置路径`"
        @click="copyText(result.path, '配置路径已复制')"
      />
    </div>
  </UiAlert>

  <DisclosureSection
    v-if="agentStatuses.length"
    title="客户端配置位置"
    description="查看读取状态，点击路径图标复制配置位置；修改后客户端可能需要重新加载配置。"
    icon="mdi-folder-open"
    class="mb-5"
  >
    <div class="agent-grid">
      <div v-for="status in agentStatuses" :key="status.key">
        <div class="flex items-center flex-wrap gap-2">
          <span class="font-medium">{{ status.name }}</span>
          <UiBadge size="x-small" label :color="status.error ? 'error' : status.exists ? 'success' : undefined">{{
            agentStatusLabel(status)
          }}</UiBadge>
          <TooltipButton
            :text="status.path ? `复制 ${status.name} 配置路径` : '未解析到配置路径'"
            icon="mdi-folder-marker-outline"
            size="x-small"
            :disabled="!status.path"
            :aria-label="`复制 ${status.name} 配置路径`"
            @click="copyText(status.path, '配置路径已复制')"
          />
        </div>
        <div v-if="status.error" class="text-xs text-destructive mt-1">{{ status.error }}</div>
      </div>
    </div>
  </DisclosureSection>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import DisclosureSection from '@/shared/components/layout/DisclosureSection.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import type { AgentStatus, AgentResult } from '@/types'

defineProps<{ agentStatuses: AgentStatus[] }>()
const saveResults = defineModel<AgentResult[] | null>({ required: true })
const { copyText } = useClipboard()
const saveResultsAllOk = computed(() => saveResults.value?.every(result => result.ok) ?? false)
const agentStatusLabel = (status: AgentStatus) => {
  if (status.error) return '读取失败'
  if (!status.path) return '路径未知'
  return status.exists ? `${status.count} 个 MCP · ${status.active} 个启用` : '文件不存在'
}
</script>

<style scoped>
@reference "@/styles/index.css";

.agent-grid {
  @apply grid gap-x-4 gap-y-2 [grid-template-columns:repeat(auto-fit,_minmax(min(100%,_220px),_1fr))];
}
</style>
