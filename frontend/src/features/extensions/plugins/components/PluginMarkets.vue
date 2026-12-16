<template>
  <section class="space-y-4" aria-labelledby="plugin-markets-heading">
    <div class="border-b border-border pb-3">
      <h3 id="plugin-markets-heading" class="font-semibold">市场源</h3>
      <p class="mt-1 text-sm text-muted-foreground">市场源决定当前客户端能发现和安装哪些插件。</p>
    </div>
    <ul v-if="markets?.length" class="divide-y divide-border">
      <li v-for="market in markets" :key="market.name" class="flex flex-wrap items-center gap-3 py-3">
        <div class="min-w-0 flex-1 break-all text-sm">
          <div class="flex flex-wrap items-center gap-2">
            <strong>{{ market.name }}</strong>
            <UiBadge v-if="market.bundled" size="x-small" color="info">客户端捆绑</UiBadge>
          </div>
          <p v-if="market.source !== market.name" class="mt-1 text-xs text-muted-foreground">{{ market.source }}</p>
        </div>
        <UiButton
          v-if="market.removable"
          size="small"
          variant="text"
          color="error"
          :disabled="changesBlocked"
          @click="emit('change', 'remove', agent === 'dsh' ? market.source : market.name)"
          >移除</UiButton
        >
      </li>
    </ul>
    <p v-else-if="!loading && !error" class="text-sm text-muted-foreground">当前目录没有返回市场源。</p>
    <form class="flex flex-wrap items-end gap-3" @submit.prevent="emit('change', 'add', marketSource)">
      <UiInput
        v-model.trim="marketSource"
        :label="agent === 'dsh' ? 'HTTPS 插件索引地址' : '市场仓库或地址'"
        class="min-w-0 flex-1"
        density="compact"
        hide-details
      />
      <UiButton
        type="submit"
        variant="tonal"
        :disabled="changesBlocked || !marketSource || (agent === 'dsh' && !profile)"
        >添加市场源</UiButton
      >
    </form>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import type { PluginMarket, PluginAgent } from '@/types/agent-plugins'

defineProps<{
  markets?: PluginMarket[]
  agent: PluginAgent
  profile: string
  loading: boolean
  error: string
  changesBlocked: boolean
}>()
const marketSource = defineModel<string>({ required: true })
const emit = defineEmits<{ change: [operation: 'add' | 'remove', source: string] }>()
</script>
