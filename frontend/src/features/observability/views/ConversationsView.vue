<template>
  <div class="conversation-view">
    <PageHeader v-if="!embedded" title="对话" description="查看会话状态、真实输入与请求链路，追踪一次对话使用的渠道和模型。" />
    <ConversationToolbar
      v-model:search-text="searchText"
      v-model:kind-filter="kindFilter"
      v-model:status-filter="statusFilter"
      v-model:order-mode="orderMode"
      :hide-search="hideSearch"
      :loading="loading"
      :count="conversations.length"
      :total="totalConversations"
      @refresh="loadConversations()"
      @delete-all="openDeleteAllDialog"
    />

    <UiAlert v-if="loadError" type="error" variant="tonal" density="compact" class="mb-4">{{ loadError }}<span v-if="conversations.length">；下方保留上次成功加载的结果。</span></UiAlert>

    <ConversationTable
      v-model:page="page"
      v-model:items-per-page="pageSize"
      :items="conversations"
      :total="totalConversations"
      :loading="loading"
      :now="now"
      @open-detail="openDetailDialog"
      @copy-id="copyText"
      @open-trace="openTraceDialog"
      @open-name="openNameDialog"
      @open-route="openRouteDialog"
      @clear-route="clearRoute"
      @open-delete="openDeleteDialog"
    />

    <AppDialog v-model="routeDialog" title="设置固定渠道" size="md">
      <div class="mb-3 text-sm text-muted-foreground">
        {{ editingConversation?.id }}
      </div>
      <div class="mb-3">
        <UiBadge size="small" variant="tonal">{{ editingConversation?.apiKind }}</UiBadge>
      </div>
      <UiSelect
        v-model="selectedChannelId"
        :items="routeChannelItems"
        label="渠道"
        :error-messages="routeOptionsError"
        variant="outlined"
        density="compact"
        class="mt-3"
      />
      <template #actions>
        <UiButton variant="text" @click="routeDialog = false">取消</UiButton>
        <UiButton color="primary" :loading="saving" @click="saveRoute">保存</UiButton>
      </template>
    </AppDialog>

    <AppDialog v-model="nameDialog" title="给对话命名" size="md">
      <div class="text-sm text-muted-foreground mb-3">{{ editingNameConversation?.id }}</div>
      <UiInput
        v-model="conversationName"
        label="对话名称"
        maxlength="120"
        counter="120"
        variant="outlined"
        density="compact"
        autofocus
        @keyup.enter="saveName"
      />
      <template #actions>
        <UiButton variant="text" @click="nameDialog = false">取消</UiButton>
        <UiButton color="primary" :loading="saving" @click="saveName">保存</UiButton>
      </template>
    </AppDialog>

    <ConfirmDialog
      v-model="deleteDialog"
      title="删除对话"
      :message="`确定删除“${deletingConversation?.name || deletingConversation?.firstPrompt || deletingConversation?.id}”吗？此操作会删除该对话的提示词、图片指纹、图片理解结果、固定渠道设置和 Responses 持久化会话链，且无法恢复。`"
      confirm-text="删除"
      :loading="saving"
      @confirm="deleteConversation"
    />

    <AppDialog v-model="deleteAllDialog" title="清空全部对话" size="md">
      此操作会删除全部对话、图片理解结果、固定渠道设置和 Responses 持久化会话链，且无法恢复。
      <UiInput
        v-model="deleteAllConfirmation"
        label="输入 清空全部 以确认"
        variant="outlined"
        density="compact"
        class="mt-4"
        autofocus
        @keyup.enter="deleteAllConversations"
      />
      <template #actions>
        <UiButton variant="text" @click="deleteAllDialog = false">取消</UiButton>
        <UiButton color="error" :disabled="deleteAllConfirmation !== '清空全部'" :loading="saving" @click="deleteAllConversations">清空全部</UiButton>
      </template>
    </AppDialog>

    <!-- 详情 Dialog -->
    <ConversationDetailDialog
      v-model="detailDialog"
      v-model:detail-name="detailName"
      :conversation="selectedConversation"
      :saving-name="savingName"
      @save-name="saveDetailName"
      @open-trace="traceDialog = true"
      @open-route="openRouteOverrideFromDetail"
      @delete="openDeleteDialog"
      @copy-text="copyText"
    />
    <ConversationTraceDialog v-if="traceDialog && selectedConversation" v-model="traceDialog" :conversation="selectedConversation" />
  </div>
</template>

<script setup lang="ts">
const props = defineProps<{ embedded?: boolean; hideSearch?: boolean; externalSearch?: string }>()
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import ConversationToolbar from '@/features/observability/components/conversation/ConversationToolbar.vue'
import ConversationTable from '@/features/observability/components/conversation/ConversationTable.vue'
import ConversationDetailDialog from '@/features/observability/components/conversation/ConversationDetailDialog.vue'
import ConversationTraceDialog from '@/features/observability/components/conversation/ConversationTraceDialog.vue'
import type { ConversationEntry, ConversationKind, ConversationRouteOptionChannel } from '@/types'
import { observabilityApi } from '@/api/observability'
import { API_TABS } from '@/features/channels'
import { useToast } from '@/shared/composables/useToast'
import { useClipboard } from '@/shared/composables/useClipboard'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import type { ConversationOrderMode, ConversationStatusFilter } from '@/features/observability/utils/conversationPresentation'

const { showToast } = useToast()
const { copyText: copyToClipboard } = useClipboard()
const copyText = (text: string) => copyToClipboard(text, '已复制到剪贴板')

type RouteSelectItem = {
  title: string
  value: string
  channel: ConversationRouteOptionChannel
}

const loading = ref(false)
const saving = ref(false)
const conversations = shallowRef<ConversationEntry[]>([])
const page = ref(1)
const pageSize = ref(25)
const totalConversations = ref(0)
const loadError = ref('')
const routeOptionsError = ref('')
const searchText = ref(props.externalSearch ?? '')
watch(() => props.externalSearch, next => {
  if (props.hideSearch) searchText.value = next ?? ''
})
const kindFilter = ref<ConversationKind | null>(null)
const statusFilter = ref<ConversationStatusFilter>('all')
const orderMode = ref<ConversationOrderMode>('created')
const now = ref(Date.now())
const routeDialog = ref(false)
const editingConversation = ref<ConversationEntry | null>(null)
const selectedChannelId = ref<string | null>(null)
const nameDialog = ref(false)
const editingNameConversation = ref<ConversationEntry | null>(null)
const conversationName = ref('')
const deleteDialog = ref(false)
const deletingConversation = ref<ConversationEntry | null>(null)
const deleteAllDialog = ref(false)
const deleteAllConfirmation = ref('')
const routeOptions = ref<Record<ConversationKind, RouteSelectItem[]>>(
  API_TABS.reduce(
    (acc, kind) => { acc[kind] = []; return acc },
    {} as Record<ConversationKind, RouteSelectItem[]>,
  ),
)
let clockTimer: ReturnType<typeof setInterval> | null = null
let refreshTimer: ReturnType<typeof setInterval> | null = null
let searchTimer: ReturnType<typeof setTimeout> | null = null
let disposed = false
let conversationRequestSequence = 0
let conversationRequestsInFlight = 0

const detailDialog = ref(false)
const selectedConversation = ref<ConversationEntry | null>(null)
const detailName = ref('')
const savingName = ref(false)
const traceDialog = ref(false)
const showOperationError = (error: unknown, message: string) => {
  showToast(error instanceof Error ? `${message}：${error.message}` : message, 'error')
}

const openDetailDialog = (item: ConversationEntry) => {
  selectedConversation.value = item
  detailName.value = item.name || ''
  detailDialog.value = true
}
const openTraceDialog = (item: ConversationEntry) => {
  selectedConversation.value = item
  detailName.value = item.name || ''
  traceDialog.value = true
}

// 所有写入统一使此前启动的轮询失效，已提交结果才可更新列表。
const invalidateConversationReads = () => {
  conversationRequestSequence++
  loading.value = false
}

const updateConversation = (updated: ConversationEntry) => {
  conversations.value = conversations.value.map(item => item.id === updated.id ? updated : item)
  if (selectedConversation.value?.id === updated.id) {
    selectedConversation.value = updated
  }
}

const openNameDialog = (item: ConversationEntry) => {
  editingNameConversation.value = item
  conversationName.value = item.name || ''
  nameDialog.value = true
}

const saveName = async () => {
  if (saving.value || !editingNameConversation.value || !conversationName.value.trim()) return
  saving.value = true
  try {
    const updated = await observabilityApi.setConversationName(editingNameConversation.value.id, conversationName.value.trim())
    invalidateConversationReads()
    updateConversation(updated)
    if (selectedConversation.value?.id === updated.id) detailName.value = updated.name || ''
    nameDialog.value = false
  } catch (error) {
    showOperationError(error, '保存对话名称失败')
  } finally {
    saving.value = false
  }
}

const saveDetailName = async () => {
  const target = selectedConversation.value
  const name = detailName.value.trim()
  if (!target || !name || savingName.value || name === (target.name || '')) return
  savingName.value = true
  try {
    const updated = await observabilityApi.setConversationName(target.id, name)
    invalidateConversationReads()
    updateConversation(updated)
    if (selectedConversation.value?.id === target.id) detailName.value = updated.name || ''
  } catch (error) {
    showOperationError(error, '保存对话名称失败')
  } finally {
    savingName.value = false
  }
}

const openDeleteDialog = (item: ConversationEntry) => {
  deletingConversation.value = item
  deleteDialog.value = true
}

const deleteConversation = async () => {
  if (!deletingConversation.value) return
  saving.value = true
  try {
    const id = deletingConversation.value.id
    await observabilityApi.deleteConversation(id)
    invalidateConversationReads()
    await loadConversations()
    if (selectedConversation.value?.id === id) {
      detailDialog.value = false
      selectedConversation.value = null
    }
    deleteDialog.value = false
    showToast('对话已删除', 'success')
  } catch (error) {
    showToast(error instanceof Error ? error.message : '删除对话失败', 'error')
  } finally {
    saving.value = false
  }
}

const openDeleteAllDialog = () => {
  deleteAllConfirmation.value = ''
  deleteAllDialog.value = true
}

const deleteAllConversations = async () => {
  if (deleteAllConfirmation.value !== '清空全部') return
  saving.value = true
  try {
    await observabilityApi.deleteAllConversations()
    invalidateConversationReads()
    conversations.value = []
    totalConversations.value = 0
    page.value = 1
    selectedConversation.value = null
    detailDialog.value = false
    deleteAllDialog.value = false
    showToast('已清空全部对话', 'success')
  } catch (error) {
    showToast(error instanceof Error ? error.message : '清空全部对话失败', 'error')
  } finally {
    saving.value = false
  }
}

const openRouteOverrideFromDetail = () => {
  if (!selectedConversation.value) return
  detailDialog.value = false
  openRouteDialog(selectedConversation.value)
}

const routeChannelItems = computed(() => {
  const kind = editingConversation.value?.apiKind
  return kind ? routeOptions.value[kind] ?? [] : []
})

const loadRouteOptions = async () => {
  routeOptionsError.value = ''
  try {
    const res = await observabilityApi.getConversationRouteOptions()
    const next: Record<ConversationKind, RouteSelectItem[]> = {
      messages: [],
      responses: [],
      gemini: [],
      chat: [],
      images: [],
      embeddings: [],
      decisions: []
    }
    for (const group of res.kinds) {
      next[group.kind] = group.channels.map(ch => ({
        title: formatRouteOptionTitle(ch),
        value: ch.channelId,
        channel: ch
      }))
    }
    routeOptions.value = next
  } catch (error) {
    routeOptionsError.value = error instanceof Error ? error.message : '加载渠道选项失败'
  }
}

const loadConversations = async (silent = false) => {
  if (disposed || (silent && (document.hidden || conversationRequestsInFlight > 0))) return
  const sequence = ++conversationRequestSequence
  conversationRequestsInFlight++
  if (!silent) loading.value = true
  try {
    const res = await observabilityApi.getConversations({
      page: page.value, pageSize: pageSize.value, q: searchText.value.trim(),
      kind: kindFilter.value ?? undefined, status: statusFilter.value, order: orderMode.value
    })
    if (disposed || sequence !== conversationRequestSequence) return
    loadError.value = ''
    conversations.value = res.conversations
    totalConversations.value = res.total ?? res.conversations.length
    if (page.value > Math.max(1, Math.ceil(totalConversations.value / pageSize.value))) {
      page.value = Math.max(1, Math.ceil(totalConversations.value / pageSize.value))
      return
    }
    if (selectedConversation.value) {
      const current = res.conversations.find(item => item.id === selectedConversation.value?.id)
      if (current) selectedConversation.value = current
    }
  } catch (error) {
    if (!disposed && sequence === conversationRequestSequence) loadError.value = error instanceof Error ? error.message : '加载对话失败'
  } finally {
    conversationRequestsInFlight--
    if (sequence === conversationRequestSequence) loading.value = false
  }
}

const openRouteDialog = (item: ConversationEntry) => {
  editingConversation.value = item
  selectedChannelId.value = item.routeOverride?.channelId ?? null
  routeDialog.value = true
}

const saveRoute = async () => {
  if (!editingConversation.value || selectedChannelId.value === null) return
  saving.value = true
  try {
    const target = routeChannelItems.value.find(item => item.value === selectedChannelId.value)?.channel
    if (!target?.channelId) throw new Error('渠道选项缺少稳定 ID，请刷新后重新选择')
    const updated = await observabilityApi.setConversationRoute(
      editingConversation.value.id,
      editingConversation.value.apiKind,
      target.channelIndex,
      target.channelId
    )
    invalidateConversationReads()
    updateConversation(updated)
    routeDialog.value = false
  } catch (error) {
    showOperationError(error, '保存固定渠道失败')
  } finally {
    saving.value = false
  }
}

const clearRoute = async (item: ConversationEntry) => {
  try {
    const updated = await observabilityApi.clearConversationRoute(item.id)
    invalidateConversationReads()
    updateConversation(updated)
  } catch (error) {
    showOperationError(error, '清除固定渠道失败')
  }
}

const formatRouteOptionTitle = (channel: ConversationRouteOptionChannel): string => {
  const modelPreview = formatRouteChannelModelPreview(channel)
  return modelPreview
    ? `#${channel.channelIndex} ${channel.channelName} · ${modelPreview}`
    : `#${channel.channelIndex} ${channel.channelName}`
}

const formatRouteChannelModelPreview = (channel: ConversationRouteOptionChannel): string => {
  const defaultModel = String(channel.defaultModel || '').trim()
  if (defaultModel) return `兜底 ${defaultModel}`

  const entries = normalizeModelMappingEntries(channel.modelMapping)
  if (entries.length === 0) {
    if (channel.kind === 'messages') return 'claude'
    if (channel.kind === 'responses' || channel.kind === 'chat' || channel.kind === 'embeddings' || channel.kind === 'decisions') return 'GPT'
    if (channel.kind === 'gemini') return 'gemini'
    return ''
  }

  const preferred = pickPreferredMapping(entries, channel)
  if (!preferred) return ''
  const [source, target] = preferred
  return source === target ? target : `${source} -> ${target}`
}

const normalizeModelMappingEntries = (
  mapping?: Record<string, string[]>
): Array<readonly [string, string]> => {
  return Object.entries(mapping || {})
    .flatMap(([source, targets]) => {
      const cleanSource = source.trim()
      const targetList = Array.isArray(targets) ? targets : [targets]
      return targetList
        .map(target => [cleanSource, String(target || '').trim()] as const)
        .filter(([cleanSource, target]) => cleanSource && target)
    })
}

const pickPreferredMapping = (
  entries: Array<readonly [string, string]>,
  channel: ConversationRouteOptionChannel
): readonly [string, string] | undefined => {
  const lowerService = String(channel.serviceType || '').toLowerCase()
  const preferredTerms = channel.kind === 'messages' || lowerService.includes('claude')
    ? ['opus', 'sonnet', 'claude']
    : channel.kind === 'responses' || lowerService.includes('response') || lowerService.includes('openai') || lowerService.includes('chat')
      ? ['gpt', 'codex']
      : ['gemini']

  for (const term of preferredTerms) {
    const match = entries.find(([source]) => source.toLowerCase().includes(term))
    if (match) return match
  }

  return [...entries].sort((a, b) => a[0].localeCompare(b[0]))[0]
}

watch([page, pageSize], () => { void loadConversations() })
watch([kindFilter, statusFilter, orderMode], () => {
  if (page.value !== 1) page.value = 1
  else void loadConversations()
})
watch(searchText, () => {
  if (searchTimer) clearTimeout(searchTimer)
  // 立即使旧请求失效，防抖期间不能把旧筛选结果当成新结果。
  conversationRequestSequence++
  searchTimer = setTimeout(() => {
    if (page.value !== 1) page.value = 1
    else void loadConversations()
  }, 300)
})

onMounted(async () => {
  await Promise.all([loadRouteOptions(), loadConversations()])
  if (disposed) return
  clockTimer = setInterval(() => {
    if (!document.hidden) now.value = Date.now()
  }, 1000)
  refreshTimer = setInterval(() => {
    void loadConversations(true)
  }, 3000)
})

onUnmounted(() => {
  if (searchTimer) clearTimeout(searchTimer)
  disposed = true
  conversationRequestSequence++
  if (clockTimer) {
    clearInterval(clockTimer)
    clockTimer = null
  }
  if (refreshTimer) {
    clearInterval(refreshTimer)
    refreshTimer = null
  }
})
</script>

<style scoped src="@/features/observability/styles/conversations.css"></style>
