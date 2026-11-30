<template>
  <div>
    <PageHeader title="MCP" description="查看各客户端的原生配置。添加、修改或停用 MCP 请在对应客户端操作。">
      <UiButton variant="text" prepend-icon="mdi-refresh" :loading="loading" @click="loadList">刷新</UiButton>
    </PageHeader>

    <UiAlert v-if="error" type="error" class="mb-4">{{ error }}</UiAlert>
    <div v-if="agents.length" class="grid gap-3 md:grid-cols-2">
      <section v-for="agent in agents" :key="agent.key" class="rounded-lg border border-border p-4">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="font-medium">{{ agent.name }}</h2>
          <UiButton
            v-if="agent.path"
            icon="mdi-folder-marker-outline"
            variant="text"
            size="small"
            :aria-label="`复制 ${agent.name} 配置路径`"
            @click="copyText(agent.path, '配置路径已复制')"
          />
        </div>
        <p v-if="agent.path" class="mb-2 break-all text-xs text-muted-foreground">{{ agent.path }}</p>
        <p v-if="agent.error" class="break-words text-sm text-destructive">{{ agent.error }}</p>
        <p v-else-if="!agent.exists" class="text-sm text-muted-foreground">配置文件不存在</p>
        <p v-else-if="!grouped.get(agent.key)?.length" class="text-sm text-muted-foreground">未配置 MCP</p>
        <ul v-else class="divide-y divide-border">
          <li v-for="entry in grouped.get(agent.key)" :key="entry.name" class="py-2">
            <div class="flex flex-wrap items-center gap-2">
              <span class="break-all text-sm">{{ entry.name }}</span>
              <UiBadge size="small" :color="entry.error ? 'warning' : entry.enabled ? 'success' : undefined">
                {{ entry.error ? '无法识别' : entry.enabled ? '已配置启用' : '已停用' }}
              </UiBadge>
            </div>
            <p v-if="entry.error" class="mt-1 break-words text-xs text-muted-foreground">{{ entry.error }}</p>
          </li>
        </ul>
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '@/api'
import type { AgentStatus, DetectedMcpServer, McpAgentKey } from '@/types'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'

const { copyText } = useClipboard()
const auth = useAuthStore()
const agents = ref<AgentStatus[]>([])
const detected = ref<DetectedMcpServer[]>([])
const loading = ref(false)
const error = ref('')
let active: AbortController | undefined
const grouped = computed(() => {
  const result = new Map<McpAgentKey, DetectedMcpServer[]>()
  for (const entry of detected.value) {
    let entries = result.get(entry.agent)
    if (!entries) result.set(entry.agent, entries = [])
    entries.push(entry)
  }
  return result
})

async function loadList() {
  if (loading.value) return
  const request = new AbortController()
  active = request
  loading.value = true
  error.value = ''
  agents.value = []
  detected.value = []
  try {
    const result = await api.getMcp(request.signal)
    if (!request.signal.aborted) {
      agents.value = result.agents
      detected.value = result.detected
    }
  } catch (err) {
    if (!request.signal.aborted) error.value = apiErrorText(err)
  } finally {
    if (active === request) {
      active = undefined
      loading.value = false
    }
  }
}

onMounted(loadList)
onUnmounted(() => active?.abort())
watch(() => auth.generation, () => {
  active?.abort()
  active = undefined
  loading.value = false
  agents.value = []
  detected.value = []
  error.value = ''
})
</script>
