<template>
  <div>
    <DraftGuard :dirty="dirty" :busy="saving || (loading && !!draft)" />
    <PageHeader v-if="!draft" title="搜索渠道" description="Search · 联网搜索与网页正文读取">
      <UiButton variant="outlined" prepend-icon="mdi-cog" to="/settings?section=search">联网搜索设置</UiButton>
      <UiButton prepend-icon="mdi-plus" color="primary" :disabled="!config || saving || reloadRequired" @click="edit()">添加渠道</UiButton>
    </PageHeader>
    <PageHeader v-else :title="editing ? '编辑搜索渠道' : '添加搜索渠道'" :description="draft.id" />
    <UiAlert v-if="error" :type="reloadRequired ? 'warning' : 'error'" class="mb-4">
      {{ error }}
      <UiButton v-if="!config || reloadRequired" size="small" :loading="loading" @click="requestReload">重新加载</UiButton>
    </UiAlert>
    <p v-if="loading" role="status">正在读取搜索渠道…</p>
    <SearchChannelForm v-else-if="draft" v-model="draft" :saving="saving" :readonly="reloadRequired" @cancel="cancel" @submit="saveDraft" />
    <div v-else-if="config" class="divide-y divide-border border-y border-border">
      <div v-if="channels.length" class="flex flex-wrap items-center gap-2 py-3">
        <UiInput v-model="query" class="max-w-96 grow" density="compact" clearable aria-label="搜索渠道" placeholder="名称、服务商、ID 或专业方向" />
        <UiToggleGroup v-model="operation" aria-label="按能力筛选">
          <UiButton size="small" value="all">全部</UiButton>
          <UiButton size="small" value="search">搜索</UiButton>
          <UiButton size="small" value="read">读取正文</UiButton>
        </UiToggleGroup>
        <span class="text-xs text-muted-foreground" role="status">{{ filtered.length }} / {{ channels.length }}</span>
      </div>
      <EmptyState v-else title="尚未添加搜索渠道" icon="mdi-magnify" description="添加可搜索网页或读取正文的服务商。" />
      <EmptyState v-if="channels.length && !filtered.length" title="没有匹配的渠道" icon="mdi-magnify-close">
        <UiButton variant="outlined" @click="query = ''; operation = 'all'">重置筛选</UiButton>
      </EmptyState>
      <article v-for="channel in filtered" :key="channel.id" class="grid gap-3 py-4 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] md:items-center">
        <div class="min-w-0">
          <h2 class="break-words font-semibold">{{ channel.name }}</h2>
          <div class="mt-1 flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
            <span>{{ searchProviders[channel.provider].title }} · </span>
            <code class="break-all">{{ channel.id }}</code>
            <UiButton icon="mdi-content-copy" variant="text" size="x-small" aria-label="复制渠道 ID" title="复制渠道 ID" @click="copyText(channel.id, '已复制渠道 ID')" />
          </div>
        </div>
        <div class="min-w-0 space-y-1 text-sm">
          <div class="flex flex-wrap items-center gap-2">
            <span v-for="op in channel.capabilities" :key="op" class="text-xs font-medium" :class="isDefault(channel.id, op) ? 'text-primary' : ''">
              {{ isDefault(channel.id, op) ? '默认' : '' }}{{ operationTitles[op] }}
            </span>
            <span class="text-xs text-muted-foreground">优先级 {{ channel.priority }}</span>
          </div>
          <p v-if="channel.tags?.length" class="break-words text-xs text-muted-foreground">{{ channel.tags.join(' · ') }}</p>
        </div>
        <div class="flex items-center gap-2">
          <UiSwitch :label="channel.enabled ? '已启用' : '已停用'" :model-value="channel.enabled" :aria-label="'启用 ' + channel.name" :disabled="saving || reloadRequired" @update:model-value="replace({ ...channel, enabled: $event })" />
          <UiButton v-if="channel.provider !== 'custom'" icon="mdi-test-tube" variant="text" :title="channel.enabled ? '快捷测试' : '启用后可测试'" :aria-label="'测试 ' + channel.name" :disabled="!channel.enabled" @click="testing = channel" />
          <UiButton icon="mdi-pencil" variant="text" title="编辑" :aria-label="'编辑 ' + channel.name" :disabled="saving || reloadRequired" @click="edit(channel)" />
          <UiButton icon="mdi-delete" color="error" variant="text" title="删除" :aria-label="'删除 ' + channel.name" :disabled="saving || reloadRequired" @click="remove(channel)" />
        </div>
      </article>
    </div>
    <ConfirmDialog v-bind="dialog" />
    <SearchTestDialog :channel="testing" @close="testing = null" />
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, shallowRef } from 'vue'
import { searchApi } from '@/api/search'
import type { SearchConfig, SearchChannel, SearchOperation } from '@/types/search'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import SearchChannelForm from '@/features/channels/components/SearchChannelForm.vue'
import SearchTestDialog from '@/features/channels/components/SearchTestDialog.vue'
import { newSearchChannel, operationTitles, searchProviders } from '@/features/channels/utils/searchProviders'

const config = shallowRef<SearchConfig>()
const channels = computed(() => [...(config.value?.channels ?? [])].sort((a, b) => b.priority - a.priority || a.id.localeCompare(b.id)))
const operation = ref<SearchOperation | 'all'>('all')
const query = ref<string | null>('')
const filtered = computed(() => {
  const term = query.value?.trim().toLowerCase()
  return channels.value.filter(item =>
    (operation.value === 'all' || item.capabilities.includes(operation.value))
    && (!term || [item.name, item.id, searchProviders[item.provider].title, ...item.tags].join(' ').toLowerCase().includes(term))
  )
})
const draft = ref<SearchChannel>()
const testing = ref<SearchChannel | null>(null)
const editing = computed(() => channels.value.some(item => item.id === draft.value?.id))
const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
const { askConfirm, dialog } = useConfirm()
const { copyText } = useClipboard()
const { showToast } = useToast()
const saving = ref(false)
const loading = ref(false)
const reloadRequired = ref(false)
const error = ref('')

function requestReload() {
  if (!dirty.value) return load()
  askConfirm({
    title: '重新加载搜索渠道', confirmText: '放弃并重载',
    message: '重新加载成功后将清除当前渠道草稿，使用服务器上的搜索配置。',
    action: load
  })
}

async function load() {
  if (loading.value) return
  loading.value = true
  try {
    config.value = await searchApi.getConfig()
    reloadRequired.value = false
    reset()
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    loading.value = false
  }
}

function reset() {
  draft.value = undefined
  error.value = ''
  markSaved()
}

function edit(channel?: SearchChannel) {
  error.value = ''
  draft.value = channel ? { ...channel, tags: [...channel.tags], capabilities: [...channel.capabilities] } : newSearchChannel()
  markSaved()
}

function cancel() {
  if (!dirty.value) return reset()
  askConfirm({ message: '确定放弃当前渠道的修改？', confirmText: '放弃修改', action: reset })
}

function isDefault(id: string, operation: SearchOperation) {
  return id === (operation === 'search' ? config.value?.defaultSearchId : config.value?.defaultReadId)
}

async function save(next: SearchChannel[]) {
  if (!config.value || saving.value || reloadRequired.value) return
  saving.value = true
  error.value = ''
  try {
    config.value = await searchApi.saveConfig({ ...config.value, channels: next })
    reset()
    showToast('搜索渠道已更新', 'success')
  } catch (cause) {
    const conflict = cause instanceof ApiError && cause.status === 409 && !cause.committed
    reloadRequired.value = conflict || (cause instanceof ApiError && !!cause.committed)
    if (cause instanceof ApiError && cause.committed) markSaved()
    error.value = conflict ? '搜索配置已在别处修改。请核对草稿后重新加载。' : apiErrorText(cause)
    showToast(error.value, 'error')
  } finally {
    saving.value = false
  }
}

function replace(channel: SearchChannel) {
  if (!config.value) return
  const next = [...config.value.channels]
  const index = next.findIndex(item => item.id === channel.id)
  if (index < 0) next.push(channel)
  else next[index] = channel
  return save(next)
}

function saveDraft() {
  if (draft.value) void replace(draft.value)
}

function remove(channel: SearchChannel) {
  askConfirm({
    message: '删除搜索渠道“' + channel.name + '”及其连接配置？此操作不可撤销。',
    confirmText: '删除',
    action: () => save(config.value!.channels.filter(item => item.id !== channel.id))
  })
}

onMounted(load)
</script>
