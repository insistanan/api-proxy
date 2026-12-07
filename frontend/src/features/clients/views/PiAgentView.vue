<template>
  <div class="agent-config-page piagent-page">
    <DraftGuard :dirty="providersDirty || settingsDirty || promptState.dirty" :busy="loading || editorBusy || promptState.busy" />
    <AgentConfigHeader title="pi 配置">
      <template #default>
        <UiButton variant="text" prepend-icon="mdi-refresh" :loading="loading" :disabled="editorBusy || deleteProviderDialog" @click="loadAll">刷新</UiButton>
        <UiButton color="primary" prepend-icon="mdi-content-save" :loading="savingProvider" :disabled="!selectedProvider || loading || editorBusy || deleteProviderDialog" @click="saveSelectedProvider">保存</UiButton>
      </template>
    </AgentConfigHeader>

    <UiAlert v-if="disabled" type="warning" variant="tonal" class="mb-4">
      pi-agent 配置目录不可用。请确认 <code>~/.pi/agent</code> 目录存在并可写。
    </UiAlert>

    <UiAlert v-if="loadError" type="error" variant="tonal" class="mb-4" closable @click:close="loadError = ''">
      {{ loadError }}
    </UiAlert>

    <UiAlert v-if="notice.visible" :type="notice.type" variant="tonal" density="compact" class="mb-4" closable @click:close="notice.visible = false">
      {{ notice.message }}
    </UiAlert>

    <ToolInstallBanner tool="pi" class="mb-4" />

    <UiProgress v-if="loading" indeterminate color="primary" class="mb-4" />

    <fieldset v-if="!disabled && !loading" :disabled="editorBusy || deleteProviderDialog" :inert="editorBusy || deleteProviderDialog" class="agent-config-editor">
      <AgentConfigLocation v-if="status" label="配置目录" :path="status.configDir">
        <UiBadge v-if="!status.exists" size="x-small" color="warning" label>目录不存在</UiBadge>
        <UiBadge v-else-if="!status.writable" size="x-small" color="error" label>不可写</UiBadge>
        <UiBadge v-else size="x-small" color="success" label>可写</UiBadge>
      </AgentConfigLocation>

      <!-- 默认模型设置（置顶，方便快速选定启动模型） -->
      <PiAgentModelSettingsCard
        v-model="modelSettings"
        :providers="providers"
        :thinking-levels-settings="thinkingLevelsSettings"
        :saving="savingSettings"
        @save="saveModelSettings"
      />

      <!-- 供应商 + 模型（单页上段） -->
      <div class="grid grid-cols-12 gap-4 agent-provider-layout">
        <div class="min-w-0 col-span-12 lg:col-span-4"  >
          <PiAgentProviderList :providers="providers" :selected-provider-id="selectedProviderId" @select="selectProvider" @add="addProvider" />
        </div>

        <div class="min-w-0 col-span-12 lg:col-span-8"  >
          <PiAgentProviderEditor
            v-if="selectedProvider"
            v-model:provider="selectedProvider"
            v-model:quick-pick-type="quickPickType"
            :default-base-url="defaultBaseUrl"
            :is-existing-provider="isExistingProvider"
            :testing="testing"
            :discovering="discovering"
            :deleting-provider="deletingProvider"
            :saving-provider="savingProvider"
            :thinking-levels-list="thinkingLevelsList"
            @test="testProvider"
            @discover="discoverModels"
            @remove="removeProvider"
            @save="saveSelectedProvider"
            @add-model="addModel"
            @remove-model="removeModel"
            @import-models="importProxyModelsToProvider"
          />

          <UiCard v-else elevation="0" class="empty-editor">
            <EmptyState variant="panel" icon="mdi-server-network" title="选择一个供应商或创建新的供应商" description="从左侧选择已有供应商，或点击“添加供应商”新建一个再填写协议、密钥与模型。" />
          </UiCard>
        </div>
      </div>
    </fieldset>

    <ConfirmDialog
      v-model="deleteProviderDialog"
      title="删除供应商"
      :message="`确认删除供应商“${providerToDelete?.name || providerToDelete?.id || '新供应商'}”及其模型吗？`"
      confirm-text="删除"
      :loading="deletingProvider"
      @confirm="confirmDeleteProvider"
    />

    <AgentPromptCard agent="pi" class="mt-5" @draft-state="promptState = $event" />
    <ClientDirtySaveBar
      :dirty="providersDirty || settingsDirty"
      :saving="savingProvider || savingSettings"
      :disabled="loading || editorBusy"
      :save-label="providersDirty && settingsDirty ? '保存全部修改' : providersDirty ? '保存当前供应商' : '保存默认模型设置'"
      @save="async () => { if (providersDirty) await saveSelectedProvider(); if (settingsDirty) await saveModelSettings() }"
      @discard="loadAll()"
    />
  </div>
</template>

<script setup lang="ts">
import ClientDirtySaveBar from '@/features/clients/components/ClientDirtySaveBar.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'

import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import { computed, onMounted, ref } from 'vue'
import AgentConfigHeader from '@/features/clients/components/AgentConfigHeader.vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import AgentPromptCard from '@/features/clients/components/AgentPromptCard.vue'
import ToolInstallBanner from '@/features/clients/components/ToolInstallBanner.vue'
import PiAgentModelSettingsCard from '@/features/clients/components/PiAgentModelSettingsCard.vue'
import PiAgentProviderList from '@/features/clients/components/PiAgentProviderList.vue'
import PiAgentProviderEditor from '@/features/clients/components/PiAgentProviderEditor.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { type ApiError, apiErrorText } from '@/shared/services/http'
import type { PiAgentProvider, PiAgentStatus, ApiTab, PiAgentModel } from '@/types'
import { clientConfigApi } from '@/api/clients'

import type { EditableModel, EditableProvider, ModelSettingsDraft } from '@/features/clients/utils/piAgentDraft'
import { useProxyProtocolPick } from '@/features/clients/composables/useProxyProtocolPick'
import { useProxyModelImport } from '@/features/clients/composables/useProxyModelImport'
import { buildPiAgentModel } from '@/features/clients/utils/proxyModelImport'
import { useAuthStore } from '@/shared/stores/auth'
import { parseJSONObject } from '@/shared/utils/parseJSONObject'

const promptState = ref({ dirty: false, busy: false })
const loading = ref(false)
const disabled = ref(false)
const loadError = ref('')
const notice = ref({ visible: false, type: 'success' as 'success' | 'error' | 'warning', message: '' })
const status = ref<PiAgentStatus | null>(null)

const thinkingLevelsList = [
  { key: 'minimal', label: '最低' },
  { key: 'low', label: '低' },
  { key: 'medium', label: '中' },
  { key: 'high', label: '高' },
  { key: 'xhigh', label: '极高' },
  { key: 'max', label: '最高' }
]

const thinkingLevelsSettings = [
  { title: '关闭', value: 'off' },
  ...thinkingLevelsList.map(({ key, label }) => ({ title: label, value: key }))
]

// 渠道类型 -> pi-agent 协议映射
const protocolForChannelType: Record<ApiTab, string> = {
  messages: 'anthropic-messages',
  responses: 'openai-responses',
  gemini: 'google-generative-ai',
  chat: 'openai-completions',
  images: 'openai-completions',
  embeddings: 'openai-completions',
  decisions: 'openai-completions'
}

const providers = ref<EditableProvider[]>([])
const providerBaselines = ref<Record<string, string>>({})
const providersDirty = computed(() => providers.value.some(provider => providerBaselines.value[provider.localId] !== JSON.stringify(provider)))
const selectedProviderId = ref('')
const providersRevision = ref('')
const savingProvider = ref(false)
const deleteProviderDialog = ref(false)
const deletingProvider = ref(false)
const deleteProviderError = ref('')
const providerToDelete = ref<{
  localId: string
  id: string
  name: string
  persisted: boolean
  revision: string
} | null>(null)
const testing = ref(false)
const discovering = ref(false)
const modelSettings = ref<ModelSettingsDraft>({ defaultProvider: '', defaultModel: '', defaultThinkingLevel: '', enabledModels: [] })
const { dirty: settingsDirty, markSaved: markSettingsSaved } = useDraftSnapshot(() => modelSettings.value)
const settingsRevision = ref('')
const savingSettings = ref(false)
const { importing, importModels } = useProxyModelImport(
  message => { notice.value = { visible: true, type: 'success', message } },
  (error, fallback) => handleApiError(error, fallback)
)
const editorBusy = computed(() => savingProvider.value || savingSettings.value || deletingProvider.value || testing.value || discovering.value || importing.value || protocolLoading.value)

const selectedProvider = computed({
  get: () => providers.value.find(p => p.localId === selectedProviderId.value) ?? null,
  set: value => {
    if (!value) return
    const index = providers.value.findIndex(p => p.localId === value.localId)
    if (index >= 0) providers.value[index] = value
  }
})
const isExistingProvider = computed(() => Boolean(selectedProvider.value?.persisted))
const localID = () => `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`

// 安全字符串：任何 undefined/null 都转为 ''
const s = (v: unknown): string => (v == null ? '' : String(v))

// 安全 JSON 化
const toJSON = (v: unknown): string => {
  if (!v || typeof v !== 'object') return ''
  const keys = Object.keys(v as Record<string, unknown>)
  return keys.length ? JSON.stringify(v, null, 2) : ''
}

// 连接本代理（协议选择）
const applyProtocol = (type: ApiTab, baseUrl: string) => {
  const provider = selectedProvider.value
  if (!provider || editorBusy.value || loading.value) return
  const proxyBaseUrl = baseUrl.replace(/\/$/, '')
  const { apiKey } = useAuthStore()
  provider.api = protocolForChannelType[type]
  // OpenAI 协议的 SDK 需要显式指定 /v1。
  provider.baseUrl = provider.api.startsWith('openai-') ? `${proxyBaseUrl}/v1` : proxyBaseUrl
  if (apiKey) provider.apiKey = apiKey
}

const { selectedType: quickPickType, defaultBaseUrl, loading: protocolLoading } = useProxyProtocolPick(selectedProviderId, applyProtocol)

const toEditableModel = (m: PiAgentModel): EditableModel => {
  const tlMap = m.thinkingLevelMap ?? {}
  const tlEnabled: Record<string, boolean> = {}
  const tlValue: Record<string, string> = {}
  for (const { key } of thinkingLevelsList) {
    // pi 语义：缺省 = 默认支持；null = 不支持（隐藏）；字符串 = 上游实际取值
    const val = tlMap[key]
    tlEnabled[key] = val !== null
    tlValue[key] = typeof val === 'string' ? val : ''
  }
  const cost = m.cost
  const input = m.input ?? []
  return {
    localId: localID(),
    id: s(m.id),
    name: s(m.name),
    api: s(m.api),
    baseUrl: s(m.baseUrl),
    reasoning: m.reasoning ?? null,
    contextWindow: m.contextWindow ?? null,
    maxTokens: m.maxTokens ?? null,
    costInput: cost?.input ?? null,
    costOutput: cost?.output ?? null,
    costCacheRead: cost?.cacheRead ?? null,
    costCacheWrite: cost?.cacheWrite ?? null,
    tlEnabled, tlValue,
    inputTextEnabled: input.includes('text'),
    inputImage: input.includes('image'),
    headersText: toJSON(m.headers),
    compatText: toJSON(m.compat)
  }
}

// 后端 provider → 编辑 provider
const toEditableProvider = (p: PiAgentProvider): EditableProvider => {
  const models = (p.models ?? []).map(toEditableModel)
  return {
    localId: localID(),
    persisted: true,
    id: s(p.id),
    name: s(p.name),
    api: s(p.api),
    baseUrl: s(p.baseUrl),
    apiKey: '',
    authHeader: (p.authHeader as boolean | null) ?? null,
    headersText: toJSON(p.headers),
    compatText: toJSON(p.compat),
    modelOverridesText: toJSON(p.modelOverrides),
    models,
    hasOAuth: (p.hasOAuth as boolean) ?? false,
    apiKeyMasked: s(p.apiKeyMasked),
    apiKeyPresent: (p.apiKeyPresent as boolean) ?? false
  }
}

// 编辑模型 → 后端模型对象
const toModelObj = (m: EditableModel): Record<string, unknown> => {
  const obj: Record<string, unknown> = {}
  obj.id = m.id
  if (m.name) obj.name = m.name
  if (m.api) obj.api = m.api
  if (m.baseUrl) obj.baseUrl = m.baseUrl
  if (m.reasoning !== null) obj.reasoning = m.reasoning
  if (m.contextWindow !== null) obj.contextWindow = m.contextWindow
  if (m.maxTokens !== null) obj.maxTokens = m.maxTokens
  const cost = { input: m.costInput, output: m.costOutput, cacheRead: m.costCacheRead, cacheWrite: m.costCacheWrite }
  if (Object.values(cost).some(v => v !== null && v !== 0)) obj.cost = cost
  // 仅 reasoning=true 时写映射：勾选 = 支持（留空取等级名），未勾选 = null（pi 中隐藏该等级）
  if (m.reasoning === true) {
    const tlMap: Record<string, string | null> = {}
    for (const { key } of thinkingLevelsList) {
      tlMap[key] = m.tlEnabled[key] ? (m.tlValue[key].trim() || key) : null
    }
    obj.thinkingLevelMap = tlMap
  }
  const input: string[] = []
  if (m.inputTextEnabled) input.push('text')
  if (m.inputImage) input.push('image')
  if (input.length) obj.input = input
  const h = parseJSONObject(m.headersText, 'headers'); if (Object.keys(h).length) obj.headers = h
  const c = parseJSONObject(m.compatText, 'compat'); if (Object.keys(c).length) obj.compat = c
  return obj
}

// 编辑 provider → 后端 provider 对象
const toProviderObj = (p: EditableProvider): Record<string, unknown> => {
  const obj: Record<string, unknown> = {}
  if (p.name) obj.name = p.name
  if (p.api) obj.api = p.api
  if (p.baseUrl) obj.baseUrl = p.baseUrl
  if (p.apiKey) obj.apiKey = p.apiKey
  if (p.authHeader !== null) obj.authHeader = p.authHeader
  const h = parseJSONObject(p.headersText, 'headers'); if (Object.keys(h).length) obj.headers = h
  const c = parseJSONObject(p.compatText, 'compat'); if (Object.keys(c).length) obj.compat = c
  const o = parseJSONObject(p.modelOverridesText, 'modelOverrides'); if (Object.keys(o).length) obj.modelOverrides = o
  const blankModel = p.models.find(m => !m.id.trim())
  if (blankModel) throw new Error('模型 ID 不能为空；请填写或删除空模型')
  const models = p.models.map(toModelObj)
  if (models.length) obj.models = models
  return obj
}

const selectProvider = (id: string) => { selectedProviderId.value = id }

const addProvider = () => {
  const draft: EditableProvider = {
    localId: localID(), persisted: false, id: '', name: '', api: '', baseUrl: '', apiKey: '',
    authHeader: null, headersText: '', compatText: '', modelOverridesText: '',
    models: [], hasOAuth: false, apiKeyMasked: '', apiKeyPresent: false
  }
  providers.value.push(draft)
  selectedProviderId.value = draft.localId
}

// 手动新增和上游发现的模型只启用文本输入，思考等级由用户选择。
const newModelDraft = (id: string) => toEditableModel({
  id, input: ['text'], thinkingLevelMap: Object.fromEntries(thinkingLevelsList.map(({ key }) => [key, null]))
})

const addModel = () => {
  selectedProvider.value?.models.push(newModelDraft(''))
}

// 一键导入本代理模型（按所选协议分组，导入即替换）
const importProxyModelsToProvider = () => {
  const provider = selectedProvider.value
  const type = quickPickType.value
  if (!provider || !type || editorBusy.value || loading.value) return
  return importModels(type, buildPiAgentModel, models => {
    provider.models = models.map(model => toEditableModel({ ...model, thinkingLevelMap: { minimal: null, low: null } }))
  })
}

const removeModel = (index: number) => {
  if (!selectedProvider.value) return
  selectedProvider.value.models.splice(index, 1)
}

const saveSelectedProvider = async () => {
  const provider = selectedProvider.value
  if (!provider || editorBusy.value || loading.value || deleteProviderDialog.value) return
  let written = false
  savingProvider.value = true
  try {
    if (!provider.id.trim()) throw new Error('供应商标识不能为空')
    const providerObj = toProviderObj(provider)
    const existing = providers.value.find(p => p.id === provider.id && p.localId !== provider.localId)
    if (existing) throw new Error(`供应商 ${provider.id} 已存在`)
    if (provider.persisted) {
      const result = await clientConfigApi.updatePiAgentProvider(provider.id, { revision: providersRevision.value, provider: providerObj })
      providersRevision.value = result.revision
      notice.value = { visible: true, type: 'success', message: `已更新供应商 ${provider.id}` }
    } else {
      const result = await clientConfigApi.createPiAgentProvider({ id: provider.id.trim(), revision: providersRevision.value, provider: providerObj })
      providersRevision.value = result.revision
      notice.value = { visible: true, type: 'success', message: `已创建供应商 ${provider.id}` }
    }
    written = true
    provider.persisted = true
    provider.id = provider.id.trim()
    providerBaselines.value[provider.localId] = JSON.stringify(provider)
    const refreshed = await clientConfigApi.getPiAgentProviders()
    const saved = refreshed.providers.find(p => p.id === provider.id)
    if (!saved) throw new Error(`保存后未找到供应商 ${provider.id}`)
    // 只刷新本次保存的供应商，其余供应商的未保存草稿保留。
    const updated = { ...toEditableProvider(saved), localId: provider.localId }
    providers.value = providers.value.map(p => p.localId === provider.localId ? updated : p)
    providerBaselines.value[provider.localId] = JSON.stringify(updated)
  } catch (error) {
    if (written) notice.value = { visible: true, type: 'warning', message: `供应商已保存，但刷新失败: ${error instanceof Error ? error.message : '未知错误'}。请勿重复创建` }
    else handleApiError(error, '保存供应商失败')
  } finally {
    savingProvider.value = false
  }
}

const removeProvider = (localId: string) => {
  const provider = providers.value.find(p => p.localId === localId)
  if (!provider || savingProvider.value || deletingProvider.value) return
  // 固定确认时的目标与版本，避免后续选择或刷新改变待删除的配置。
  providerToDelete.value = {
    localId: provider.localId, id: provider.id, name: provider.name,
    persisted: provider.persisted, revision: providersRevision.value
  }
  deleteProviderError.value = ''
  deleteProviderDialog.value = true
}

const confirmDeleteProvider = async () => {
  const provider = providerToDelete.value
  if (!provider || deletingProvider.value) return
  deletingProvider.value = true
  deleteProviderError.value = ''
  try {
    if (provider.persisted) {
      const result = await clientConfigApi.deletePiAgentProvider(provider.id, provider.revision)
      providersRevision.value = result.revision
    }
    // 仅移除已删除的供应商，保留其他供应商尚未保存的编辑。
    providers.value = providers.value.filter(p => p.localId !== provider.localId)
    if (!selectedProvider.value) selectedProviderId.value = providers.value[0]?.localId ?? ''
    deleteProviderDialog.value = false
    notice.value = { visible: true, type: 'success', message: `已删除供应商 ${provider.name || provider.id || '新供应商'}` }
  } catch (error) {
    deleteProviderError.value = handleApiError(error, '删除供应商失败')
    const apiError = error as ApiError
    if (apiError?.code === 'revision_conflict' || apiError?.code === 'revision_required') {
      // 刷新后需重新确认目标，不能重复提交旧版本的删除请求。
      deleteProviderDialog.value = false
    }
  } finally {
    deletingProvider.value = false
  }
}

const testProvider = async () => {
  const provider = selectedProvider.value
  if (!provider || editorBusy.value || loading.value || deleteProviderDialog.value) return
  testing.value = true
  try {
    if (!provider.baseUrl.trim()) throw new Error('请先填写 Base URL')
    const result = await clientConfigApi.testPiAgentProvider(provider.id, { baseUrl: provider.baseUrl.trim(), apiKey: provider.apiKey || undefined, api: provider.api || undefined })
    if (result.success) {
      notice.value = { visible: true, type: 'success', message: `连通性测试通过（${result.latencyMs}ms，HTTP ${result.statusCode}）` }
    } else {
      notice.value = { visible: true, type: 'error', message: result.error || '连通性测试失败' }
    }
  } catch (error) {
    handleApiError(error, '连通性测试失败')
  } finally {
    testing.value = false
  }
}

const discoverModels = async () => {
  const provider = selectedProvider.value
  if (!provider || editorBusy.value || loading.value || deleteProviderDialog.value) return
  discovering.value = true
  try {
    if (!provider.baseUrl.trim()) throw new Error('请先填写 Base URL')
    const result = await clientConfigApi.discoverPiAgentModels(provider.id, { baseUrl: provider.baseUrl.trim(), apiKey: provider.apiKey || undefined, api: provider.api || undefined })
    if (result.success && result.models?.length) {
      const existing = new Set(provider.models.map(m => m.id).filter(Boolean))
      for (const modelID of result.models) {
        if (existing.has(modelID)) continue
        provider.models.push(newModelDraft(modelID))
        existing.add(modelID)
      }
      notice.value = { visible: true, type: 'success', message: `发现 ${result.models.length} 个模型候选，已加入列表（未保存）` }
    } else {
      notice.value = { visible: true, type: 'error', message: result.error || '未发现任何模型' }
    }
  } catch (error) {
    handleApiError(error, '模型发现失败')
  } finally {
    discovering.value = false
  }
}

// ---- 默认模型设置 ----
const saveModelSettings = async () => {
  if (editorBusy.value || loading.value || deleteProviderDialog.value) return
  savingSettings.value = true
  try {
    const result = await clientConfigApi.updatePiAgentModelSettings({
      revision: settingsRevision.value,
      settings: {
        defaultProvider: modelSettings.value.defaultProvider || undefined,
        defaultModel: modelSettings.value.defaultModel || undefined,
        defaultThinkingLevel: modelSettings.value.defaultThinkingLevel || undefined,
        enabledModels: modelSettings.value.enabledModels
      }
    })
    settingsRevision.value = result.revision
    markSettingsSaved()
    notice.value = { visible: true, type: 'success', message: '默认模型设置已保存' }
  } catch (error) {
    handleApiError(error, '保存默认模型设置失败')
  } finally {
    savingSettings.value = false
  }
}

// ---- 通用 ----
const handleApiError = (error: unknown, fallback: string) => {
  const apiError = error as ApiError
  if (apiError?.status === 403) {
    disabled.value = true
    notice.value = { visible: true, type: 'error', message: apiError.message || 'pi-agent 配置管理未启用' }
    return notice.value.message
  }
  if (apiError?.code === 'revision_conflict' || apiError?.code === 'revision_required') {
    notice.value = { visible: true, type: 'error', message: '配置版本已失效，当前编辑已保留。请先记录需要保留的修改，再刷新配置后重新编辑' }
    return notice.value.message
  }
  notice.value = { visible: true, type: apiError?.committed ? 'warning' : 'error', message: error instanceof Error ? apiErrorText(error) : fallback }
  return notice.value.message
}

const applyProviders = (result: Awaited<ReturnType<typeof clientConfigApi.getPiAgentProviders>>) => {
  providersRevision.value = result.revision
  const prevSelectionId = selectedProvider.value?.id ?? ''
  providers.value = result.providers.map(toEditableProvider)
  providerBaselines.value = Object.fromEntries(providers.value.map(provider => [provider.localId, JSON.stringify(provider)]))
  const target = prevSelectionId ? providers.value.find(p => p.id === prevSelectionId) : undefined
  selectedProviderId.value = target?.localId ?? providers.value[0]?.localId ?? ''
}

const applyModelSettings = (result: Awaited<ReturnType<typeof clientConfigApi.getPiAgentModelSettings>>) => {
  settingsRevision.value = result.revision
  modelSettings.value = {
    defaultProvider: result.settings.defaultProvider ?? '',
    defaultModel: result.settings.defaultModel ?? '',
    defaultThinkingLevel: result.settings.defaultThinkingLevel ?? '',
    enabledModels: result.settings.enabledModels ?? []
  }
}

const loadAll = async () => {
  if (loading.value || editorBusy.value || deleteProviderDialog.value) return
  loading.value = true
  loadError.value = ''
  try {
    status.value = await clientConfigApi.getPiAgentStatus()
    disabled.value = false
    const [loadedProviders, loadedSettings] = await Promise.all([clientConfigApi.getPiAgentProviders(), clientConfigApi.getPiAgentModelSettings()])
    applyProviders(loadedProviders)
    applyModelSettings(loadedSettings)
    markSettingsSaved()
  } catch (error) {
    loadError.value = handleApiError(error, '加载 pi-agent 配置失败')
  } finally {
    loading.value = false
  }
}

onMounted(() => loadAll())
</script>
