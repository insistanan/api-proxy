<template>
  <div class="agent-config-page piagent-page">
    <DraftGuard
      :dirty="providersDirty || settingsDirty || promptState.dirty"
      :busy="loading || editorBusy || promptState.busy"
    />
    <AgentConfigHeader title="pi 配置">
      <template #default>
        <UiButton
          variant="text"
          prepend-icon="mdi-refresh"
          :loading="loading"
          :disabled="editorBusy || deleteProviderDialog"
          @click="requestReload"
          >刷新</UiButton
        >
        <UiButton
          variant="outlined"
          prepend-icon="mdi-content-save"
          :loading="savingProvider || savingSettings"
          :disabled="!saveScope || actionBlocked || reloadRequired"
          :title="saveScope"
          @click="saveChanges"
          >{{ selectedDirty ? (settingsDirty ? '保存供应商与默认模型' : '保存当前供应商') : '保存默认模型' }}</UiButton
        >
      </template>
    </AgentConfigHeader>

    <UiAlert v-if="disabled" type="warning" class="mb-4">
      pi-agent 配置目录不可用。请确认 <code>~/.pi/agent</code> 目录存在并可写。
    </UiAlert>

    <UiAlert v-if="loadError" type="error" class="mb-4" closable @click:close="loadError = ''">
      {{ loadError }}
    </UiAlert>

    <UiAlert v-if="notice.visible" :type="notice.type" class="mb-4" closable @click:close="notice.visible = false">
      {{ notice.message }}
    </UiAlert>

    <UiAlert v-if="reloadRequired" type="warning" class="mb-3">配置已写入，请刷新核对后再进行修改。</UiAlert>
    <p
      v-if="providersDirty || settingsDirty || promptState.dirty"
      class="mb-3 break-all text-sm text-warning"
      role="status"
    >
      未保存 · {{ dirtyLabels.join('、') }}
    </p>
    <ToolInstallBanner tool="pi" class="mb-4" />

    <UiProgress v-if="loading" indeterminate color="primary" class="mb-4" />

    <AgentConfigLocation v-if="status" label="配置目录" :path="status.configDir">
      <UiBadge v-if="!status.exists" size="x-small" color="warning" label>目录不存在</UiBadge>
      <UiBadge v-else-if="!status.writable" size="x-small" color="error" label>不可写</UiBadge>
      <UiBadge v-else size="x-small" color="success" label>可写</UiBadge>
    </AgentConfigLocation>

    <fieldset
      v-if="!disabled && status && loaded"
      :disabled="actionBlocked || reloadRequired"
      :inert="actionBlocked || reloadRequired"
      class="agent-config-editor"
    >
      <!-- 默认模型设置（置顶，方便快速选定启动模型） -->
      <PiAgentModelSettingsCard
        v-model="modelSettings"
        :providers="providers"
        :thinking-levels-settings="thinkingLevelsSettings"
        :saving="savingSettings"
        @save="saveModelSettings"
      />

      <!-- 供应商 + 模型（单页上段） -->
      <AgentProviderLayout
        :providers="providerList"
        :selected="selectedProviderId"
        :editing="!!selectedProvider"
        label="供应商"
        description="添加供应商后即可填写协议、密钥与模型。"
        @select="selectProvider"
        @add="addProvider"
      >
        <PiAgentProviderEditor
          v-if="selectedProvider"
          v-model:provider="selectedProvider"
          v-model:quick-pick-type="quickPickType"
          :default-base-url="defaultBaseUrl"
          :baseline="selectedBaseline"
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
          @select-channel="applyDirectChannel"
        />
        <template #empty>
          <EmptyState
            variant="panel"
            icon="mdi-server-network"
            title="选择一个供应商或创建新的供应商"
            description="从左侧选择已有供应商，或点击“添加供应商”新建一个再填写协议、密钥与模型。"
          />
        </template>
      </AgentProviderLayout>
    </fieldset>

    <ConfirmDialog v-bind="confirmDialog" />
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
      :target="saveScope"
      :dirty="!!saveScope"
      :saving="savingProvider || savingSettings"
      :disabled="actionBlocked || reloadRequired"
      :discard-disabled="actionBlocked"
      save-label="保存修改"
      @save="saveChanges"
      @discard="discardSelection"
    />
  </div>
</template>

<script setup lang="ts">
import { runWithBusy } from '@/shared/composables/runWithBusy'

import AgentProviderLayout from '@/features/clients/components/AgentProviderLayout.vue'
import ClientDirtySaveBar from '@/features/clients/components/ClientDirtySaveBar.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'

import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import { computed, onMounted, ref } from 'vue'
import AgentConfigHeader from '@/features/clients/components/AgentConfigHeader.vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import AgentPromptCard from '@/features/clients/components/AgentPromptCard.vue'
import ToolInstallBanner from '@/features/clients/components/ToolInstallBanner.vue'
import PiAgentModelSettingsCard from '@/features/clients/components/PiAgentModelSettingsCard.vue'
import PiAgentProviderEditor from '@/features/clients/components/PiAgentProviderEditor.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { type ApiError, apiErrorText } from '@/shared/services/http'
import type { PiAgentProvider, PiAgentStatus, ApiTab, PiAgentModel, PiAgentModelSettings } from '@/types'
import { clientConfigApi } from '@/api/clients'

import type { EditableModel, EditableProvider } from '@/features/clients/utils/piAgentDraft'
import { useDirectChannelFill, useProxyProtocolPick } from '@/features/clients/composables/useProxyProtocolPick'
import { useProxyModelImport } from '@/features/clients/composables/useProxyModelImport'
import type { ClientSaveResult } from '@/features/clients/composables/useClientConfig'
import { buildPiAgentModel } from '@/features/clients/utils/proxyModelImport'
import { piProtocols } from '@/features/clients/utils/clientProtocols'
import { parseJSONObject } from '@/shared/utils/parseJSONObject'

const { askConfirm, dialog: confirmDialog } = useConfirm()
const loaded = ref(false)
const reloadRequired = ref(false)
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

const providers = ref<EditableProvider[]>([])
const providerList = computed(() =>
  providers.value.map(provider => ({
    key: provider.localId,
    id: provider.id,
    title: provider.name || provider.id,
    badge: provider.apiKeyPresent
      ? { color: 'success', text: '密钥' }
      : provider.hasOAuth
        ? { color: 'info', text: 'OAuth' }
        : undefined
  }))
)
const providerBaselines = ref<Record<string, string>>({})
const dirtyProviders = computed(() =>
  providers.value.filter(provider => providerBaselines.value[provider.localId] !== JSON.stringify(provider))
)
const providersDirty = computed(() => !!dirtyProviders.value.length)
const selectedProviderId = ref('')
const providersRevision = ref('')
const savingProvider = ref(false)
const deleteProviderDialog = ref(false)
const deletingProvider = ref(false)
const providerToDelete = ref<{
  localId: string
  id: string
  name: string
  persisted: boolean
  revision: string
} | null>(null)
const testing = ref(false)
const discovering = ref(false)
const modelSettings = ref<PiAgentModelSettings>({
  defaultProvider: '',
  defaultModel: '',
  defaultThinkingLevel: '',
  enabledModels: []
})
const { dirty: settingsDirty, markSaved: markSettingsSaved } = useDraftSnapshot(() => modelSettings.value)
const settingsRevision = ref('')
const savingSettings = ref(false)
const { importing, importModels } = useProxyModelImport(
  message => {
    notice.value = { visible: true, type: 'success', message }
  },
  (error, fallback) => handleApiError(error, fallback)
)
const editorBusy = computed(
  () =>
    savingProvider.value ||
    savingSettings.value ||
    deletingProvider.value ||
    testing.value ||
    discovering.value ||
    importing.value ||
    protocolLoading.value
)
const actionBlocked = computed(
  () =>
    editorBusy.value ||
    loading.value ||
    deleteProviderDialog.value ||
    disabled.value ||
    status.value?.writable === false
)
const notify = (message: string, type: 'success' | 'error' | 'warning' = 'success') => {
  notice.value = { visible: true, type, message }
}

const selectedProvider = computed({
  get: () => providers.value.find(p => p.localId === selectedProviderId.value) ?? null,
  set: value => {
    if (!value) return
    const index = providers.value.findIndex(p => p.localId === value.localId)
    if (index >= 0) providers.value[index] = value
  }
})
const selectedDirty = computed(() => !!selectedProvider.value && dirtyProviders.value.includes(selectedProvider.value))
const selectedBaseline = computed<EditableProvider | undefined>(() => {
  const saved = providerBaselines.value[selectedProviderId.value]
  return saved ? JSON.parse(saved) : undefined
})
const savedModelSettings = ref<PiAgentModelSettings>()
const providerLabel = (provider: EditableProvider) => `供应商 ${provider.id || provider.name || '未命名'}`
const saveScope = computed(() =>
  [
    selectedDirty.value && selectedProvider.value && providerLabel(selectedProvider.value),
    settingsDirty.value && '默认模型'
  ]
    .filter(Boolean)
    .join('、')
)
const dirtyLabels = computed(() =>
  [
    ...dirtyProviders.value.map(providerLabel),
    settingsDirty.value && '默认模型',
    promptState.value.dirty && '提示词（单独保存）'
  ].filter(Boolean)
)

function discardSelection() {
  if (reloadRequired.value) return requestReload()
  askConfirm({
    title: '放弃选中的修改？',
    message: `将放弃${saveScope.value}的修改，保留其他供应商和提示词草稿。`,
    confirmText: '放弃修改',
    action: () => {
      if (selectedDirty.value && selectedProvider.value) {
        if (selectedBaseline.value) selectedProvider.value = structuredClone(selectedBaseline.value)
        else {
          providers.value = providers.value.filter(item => item.localId !== selectedProviderId.value)
          selectedProviderId.value = providers.value[0]?.localId ?? ''
        }
      }
      if (settingsDirty.value && savedModelSettings.value) {
        modelSettings.value = {
          ...savedModelSettings.value,
          enabledModels: [...savedModelSettings.value.enabledModels]
        }
      }
    }
  })
}

function requestReload() {
  if (!providersDirty.value && !settingsDirty.value) return loadAll()
  askConfirm({
    title: '重新读取 pi 配置？',
    message: '将放弃所有供应商和默认模型修改。提示词草稿不受影响。',
    confirmText: '放弃并重读',
    action: async () => {
      await loadAll()
    }
  })
}

async function saveChanges() {
  if (actionBlocked.value || reloadRequired.value) return
  const saveProvider = selectedDirty.value
  const saveDefault = settingsDirty.value
  if (saveProvider) {
    if ((await saveSelectedProvider()) !== 'saved') {
      if (saveDefault) notice.value.message += '。默认模型未执行。'
      return
    }
  }
  if (saveDefault) {
    const providerResult = saveProvider ? notice.value.message + '。' : ''
    await saveModelSettings()
    notice.value.message = providerResult + notice.value.message
  }
}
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
  provider.api = piProtocols.apiFor(type)
  // OpenAI 协议的 SDK 需要显式指定 /v1。
  provider.baseUrl = provider.api.startsWith('openai-') ? `${proxyBaseUrl}/v1` : proxyBaseUrl
}

const {
  selectedType: quickPickType,
  defaultBaseUrl,
  loading: protocolLoading
} = useProxyProtocolPick(selectedProviderId, applyProtocol)

const applyDirectChannel = useDirectChannelFill(
  'pi',
  () => !selectedProvider.value || editorBusy.value || loading.value,
  ({ protocol, baseUrl, apiKey }) => {
    const provider = selectedProvider.value!
    provider.api = piProtocols.apiFor(protocol)
    provider.baseUrl = baseUrl
    provider.apiKey = apiKey
  },
  notify
)

const toEditableModel = (m: PiAgentModel): EditableModel => {
  return {
    localId: localID(),
    id: s(m.id),
    name: s(m.name),
    api: s(m.api),
    baseUrl: s(m.baseUrl),
    reasoning: m.reasoning ?? null,
    contextWindow: m.contextWindow ?? null,
    maxTokens: m.maxTokens ?? null,
    cost: {
      input: m.cost?.input ?? null,
      output: m.cost?.output ?? null,
      cacheRead: m.cost?.cacheRead ?? null,
      cacheWrite: m.cost?.cacheWrite ?? null
    },
    thinkingLevels: Object.fromEntries(
      thinkingLevelsList.map(({ key }) => {
        const value = m.thinkingLevelMap?.[key]
        return [key, { enabled: value !== null, value: typeof value === 'string' ? value : '' }]
      })
    ),
    input: ['text', 'image'].filter(kind => m.input?.includes(kind)),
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
    authHeader: p.authHeader ?? null,
    headersText: toJSON(p.headers),
    compatText: toJSON(p.compat),
    modelOverridesText: toJSON(p.modelOverrides),
    models,
    hasOAuth: p.hasOAuth ?? false,
    apiKeyMasked: s(p.apiKeyMasked),
    apiKeyPresent: p.apiKeyPresent ?? false
  }
}

// 编辑模型 → 后端模型对象
const toModelObj = (m: EditableModel): Record<string, unknown> => {
  const obj: Record<string, unknown> = { id: m.id }
  if (m.name) obj.name = m.name
  if (m.api) obj.api = m.api
  if (m.baseUrl) obj.baseUrl = m.baseUrl
  if (m.reasoning !== null) obj.reasoning = m.reasoning
  if (m.contextWindow !== null) obj.contextWindow = m.contextWindow
  if (m.maxTokens !== null) obj.maxTokens = m.maxTokens
  if (Object.values(m.cost).some(v => v !== null && v !== 0)) obj.cost = m.cost
  // 仅 reasoning=true 时写映射：勾选 = 支持（留空取等级名），未勾选 = null（pi 中隐藏该等级）
  if (m.reasoning === true) {
    obj.thinkingLevelMap = Object.fromEntries(
      thinkingLevelsList.map(({ key }) => {
        const { enabled, value } = m.thinkingLevels[key]
        return [key, enabled ? value.trim() || key : null]
      })
    )
  }
  if (m.input.length) obj.input = m.input
  const h = parseJSONObject(m.headersText, 'headers')
  if (Object.keys(h).length) obj.headers = h
  const c = parseJSONObject(m.compatText, 'compat')
  if (Object.keys(c).length) obj.compat = c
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
  const h = parseJSONObject(p.headersText, 'headers')
  if (Object.keys(h).length) obj.headers = h
  const c = parseJSONObject(p.compatText, 'compat')
  if (Object.keys(c).length) obj.compat = c
  const o = parseJSONObject(p.modelOverridesText, 'modelOverrides')
  if (Object.keys(o).length) obj.modelOverrides = o
  const blankModel = p.models.find(m => !m.id.trim())
  if (blankModel) throw new Error('模型 ID 不能为空；请填写或删除空模型')
  const models = p.models.map(toModelObj)
  if (models.length) obj.models = models
  return obj
}

const selectProvider = (id: string) => {
  selectedProviderId.value = id
}

const addProvider = () => {
  const draft: EditableProvider = {
    localId: localID(),
    persisted: false,
    id: '',
    name: '',
    api: '',
    baseUrl: '',
    apiKey: '',
    authHeader: null,
    headersText: '',
    compatText: '',
    modelOverridesText: '',
    models: [],
    hasOAuth: false,
    apiKeyMasked: '',
    apiKeyPresent: false
  }
  providers.value.push(draft)
  selectedProviderId.value = draft.localId
}

// 手动新增和上游发现的模型只启用文本输入，思考等级由用户选择。
const newModelDraft = (id: string) =>
  toEditableModel({
    id,
    input: ['text'],
    thinkingLevelMap: Object.fromEntries(thinkingLevelsList.map(({ key }) => [key, null]))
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

const saveSelectedProvider = async (): Promise<ClientSaveResult> => {
  const provider = selectedProvider.value
  if (!provider || actionBlocked.value || reloadRequired.value) return 'blocked'
  let written = false
  const result = await runWithBusy(
    savingProvider,
    async () => {
      if (!provider.id.trim()) throw new Error('供应商标识不能为空')
      const providerObj = toProviderObj(provider)
      const existing = providers.value.find(p => p.id === provider.id && p.localId !== provider.localId)
      if (existing) throw new Error(`供应商 ${provider.id} 已存在`)
      const request = { revision: providersRevision.value, provider: providerObj }
      const result = provider.persisted
        ? await clientConfigApi.updatePiAgentProvider(provider.id, request)
        : await clientConfigApi.createPiAgentProvider({ ...request, id: provider.id.trim() })
      providersRevision.value = result.revision
      notify(`已${provider.persisted ? '更新' : '创建'}供应商 ${provider.id}`)
      written = true
      provider.persisted = true
      provider.id = provider.id.trim()
      providerBaselines.value[provider.localId] = JSON.stringify(provider)
      const refreshed = await clientConfigApi.getPiAgentProviders()
      const saved = refreshed.providers.find(p => p.id === provider.id)
      if (!saved) throw new Error(`保存后未找到供应商 ${provider.id}`)
      // 只刷新本次保存的供应商，其余供应商的未保存草稿保留。
      const updated = { ...toEditableProvider(saved), localId: provider.localId }
      providers.value = providers.value.map(p => (p.localId === provider.localId ? updated : p))
      providerBaselines.value[provider.localId] = JSON.stringify(updated)
      return 'saved' as const
    },
    error => {
      if (written || (error as ApiError)?.committed) reloadRequired.value = true
      if (written)
        notify(
          `供应商已保存，但刷新失败: ${error instanceof Error ? error.message : '未知错误'}。请勿重复创建`,
          'warning'
        )
      else {
        handleApiError(error, '保存供应商失败')
        notice.value.message = providerLabel(provider) + ' · ' + notice.value.message
      }
    }
  )
  return result ?? (written || reloadRequired.value ? 'committed' : 'failed')
}

const removeProvider = (localId: string) => {
  const provider = providers.value.find(p => p.localId === localId)
  if (!provider || savingProvider.value || deletingProvider.value) return
  // 固定确认时的目标与版本，避免后续选择或刷新改变待删除的配置。
  providerToDelete.value = {
    localId: provider.localId,
    id: provider.id,
    name: provider.name,
    persisted: provider.persisted,
    revision: providersRevision.value
  }
  deleteProviderDialog.value = true
}

const confirmDeleteProvider = () => {
  const provider = providerToDelete.value
  if (!provider || deletingProvider.value) return
  return runWithBusy(
    deletingProvider,
    async () => {
      if (provider.persisted) {
        const result = await clientConfigApi.deletePiAgentProvider(provider.id, provider.revision)
        providersRevision.value = result.revision
      }
      // 仅移除已删除的供应商，保留其他供应商尚未保存的编辑。
      providers.value = providers.value.filter(p => p.localId !== provider.localId)
      if (!selectedProvider.value) selectedProviderId.value = providers.value[0]?.localId ?? ''
      deleteProviderDialog.value = false
      notify(`已删除供应商 ${provider.name || provider.id || '新供应商'}`)
    },
    error => {
      handleApiError(error, '删除供应商失败')
      const apiError = error as ApiError
      if (apiError?.committed) {
        reloadRequired.value = true
        deleteProviderDialog.value = false
      } else if (apiError?.code === 'revision_conflict' || apiError?.code === 'revision_required') {
        // 刷新后需重新确认目标，不能重复提交旧版本的删除请求。
        deleteProviderDialog.value = false
      }
    }
  )
}

function probeInput(provider: EditableProvider) {
  const baseUrl = provider.baseUrl.trim()
  if (!baseUrl) throw new Error('请先填写 Base URL')
  return { baseUrl, apiKey: provider.apiKey || undefined, api: provider.api || undefined }
}

const testProvider = () => {
  const provider = selectedProvider.value
  if (!provider || actionBlocked.value) return
  return runWithBusy(
    testing,
    async () => {
      const result = await clientConfigApi.testPiAgentProvider(provider.id, probeInput(provider))
      if (result.success) {
        notify(`连通性测试通过（${result.latencyMs}ms，HTTP ${result.statusCode}）`)
      } else {
        notify(result.error || '连通性测试失败', 'error')
      }
    },
    error => {
      handleApiError(error, '连通性测试失败')
    }
  )
}

const discoverModels = () => {
  const provider = selectedProvider.value
  if (!provider || actionBlocked.value) return
  return runWithBusy(
    discovering,
    async () => {
      const result = await clientConfigApi.discoverPiAgentModels(provider.id, probeInput(provider))
      if (result.success && result.models?.length) {
        const existing = new Set(provider.models.map(m => m.id).filter(Boolean))
        for (const modelID of result.models) {
          if (existing.has(modelID)) continue
          provider.models.push(newModelDraft(modelID))
          existing.add(modelID)
        }
        notify(`发现 ${result.models.length} 个模型候选，已加入列表（未保存）`)
      } else {
        notify(result.error || '未发现任何模型', 'error')
      }
    },
    error => {
      handleApiError(error, '模型发现失败')
    }
  )
}

function confirmModelBaseline() {
  savedModelSettings.value = { ...modelSettings.value, enabledModels: [...modelSettings.value.enabledModels] }
  markSettingsSaved()
}

const saveModelSettings = async (): Promise<ClientSaveResult> => {
  if (actionBlocked.value || reloadRequired.value) return 'blocked'
  const result = await runWithBusy(
    savingSettings,
    async () => {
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
      confirmModelBaseline()
      notify('默认模型设置已保存')
      return 'saved' as const
    },
    error => {
      if ((error as ApiError)?.committed) reloadRequired.value = true
      handleApiError(error, '保存默认模型失败')
      notice.value.message = '默认模型 · ' + notice.value.message
    }
  )
  return result ?? (reloadRequired.value ? 'committed' : 'failed')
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
    notice.value = {
      visible: true,
      type: 'error',
      message: '配置版本已失效，当前编辑已保留。请先记录需要保留的修改，再刷新配置后重新编辑'
    }
    return notice.value.message
  }
  notice.value = {
    visible: true,
    type: apiError?.committed ? 'warning' : 'error',
    message: error instanceof Error ? apiErrorText(error) : fallback
  }
  return notice.value.message
}

const applyProviders = (result: Awaited<ReturnType<typeof clientConfigApi.getPiAgentProviders>>) => {
  providersRevision.value = result.revision
  const prevSelectionId = selectedProvider.value?.id ?? ''
  providers.value = result.providers.map(toEditableProvider)
  providerBaselines.value = Object.fromEntries(
    providers.value.map(provider => [provider.localId, JSON.stringify(provider)])
  )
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

const loadAll = () => {
  if (editorBusy.value || loading.value || deleteProviderDialog.value) return
  loadError.value = ''
  return runWithBusy(
    loading,
    async () => {
      status.value = await clientConfigApi.getPiAgentStatus()
      disabled.value = false
      const [loadedProviders, loadedSettings] = await Promise.all([
        clientConfigApi.getPiAgentProviders(),
        clientConfigApi.getPiAgentModelSettings()
      ])
      applyProviders(loadedProviders)
      applyModelSettings(loadedSettings)
      confirmModelBaseline()
      loaded.value = true
      reloadRequired.value = false
      notice.value.visible = false
    },
    error => {
      loadError.value = handleApiError(error, '加载 pi-agent 配置失败')
    }
  )
}

onMounted(() => loadAll())
</script>
