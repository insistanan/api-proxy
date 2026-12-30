<template>
  <div class="agent-config-page piagent-page piroam-page">
    <DraftGuard :dirty="providersDirty || promptState.dirty" :busy="loading || editorBusy || promptState.busy" />
    <PiConfigTabs />
    <AgentConfigHeader title="Pi Roam 配置">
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
          :loading="savingProvider"
          :disabled="!saveScope || actionBlocked || reloadRequired"
          :title="saveScope"
          @click="saveChanges"
          >保存当前供应商</UiButton
        >
      </template>
    </AgentConfigHeader>

    <UiAlert v-if="disabled" type="warning" class="mb-4"> Pi Roam 配置管理不可用。 </UiAlert>

    <UiAlert v-if="loadError" type="error" class="mb-4" closable @click:close="loadError = ''">
      {{ loadError }}
    </UiAlert>

    <UiAlert v-if="notice.visible" :type="notice.type" class="mb-4" closable @click:close="notice.visible = false">
      {{ notice.message }}
    </UiAlert>

    <UiAlert v-if="reloadRequired" type="warning" class="mb-3">配置已写入，请刷新核对后再进行修改。</UiAlert>
    <p v-if="providersDirty || promptState.dirty" class="mb-3 break-all text-sm text-warning" role="status">
      未保存 · {{ dirtyLabels.join('、') }}
    </p>

    <UiProgress v-if="loading" indeterminate color="primary" class="mb-4" />

    <template v-if="status">
      <AgentConfigLocation label="Pi 共享配置目录" :path="status.sharedDir">
        <UiBadge v-if="!status.sharedWritable" size="x-small" color="error" label>不可写</UiBadge>
        <UiBadge v-else-if="!status.sharedExists" size="x-small" color="info" label>首次保存时自动创建</UiBadge>
        <UiBadge v-else size="x-small" color="success" label>可写</UiBadge>
      </AgentConfigLocation>
      <p class="mb-3 text-xs text-muted-foreground">
        共享目录中的 AGENTS.md、mcp.json 与 skills/ 对所有 Pi Roam 实例生效，不随下方实例选择变化。
      </p>

      <div class="mb-2 flex flex-wrap items-end gap-3">
        <UiSelect
          :model-value="selectedInstance"
          class="min-w-56"
          label="配置实例"
          :items="instanceItems"
          item-title="title"
          item-value="value"
          :disabled="loading || editorBusy || deleteProviderDialog || !instanceItems.length"
          @update:model-value="requestInstanceChange"
        />
        <div v-if="selectedInstanceStatus" class="flex flex-wrap items-center gap-2 pb-2">
          <UiBadge v-if="!selectedInstanceStatus.writable" size="x-small" color="error" label>目录不可写</UiBadge>
          <UiBadge v-else-if="!selectedInstanceStatus.exists" size="x-small" color="info" label
            >首次保存时自动创建</UiBadge
          >
          <UiBadge v-else size="x-small" color="success" label>目录可写</UiBadge>
          <span class="text-xs text-muted-foreground">其他实例需先在本机创建对应目录后才会出现在列表中</span>
        </div>
      </div>

      <AgentConfigLocation
        v-if="selectedInstanceStatus"
        label="实例配置文件"
        :path="selectedInstanceStatus.modelsPath"
      />
    </template>

    <UiAlert
      v-if="!disabled && loaded && selectedInstanceStatus && !selectedInstanceStatus.writable"
      type="warning"
      class="mb-4"
    >
      当前实例目录不可写，请检查目录权限后再保存。
    </UiAlert>

    <fieldset
      v-if="!disabled && status && loaded"
      :disabled="actionBlocked || reloadRequired"
      :inert="actionBlocked || reloadRequired"
      class="agent-config-editor"
    >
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
          client-label="Pi Roam"
          :api-options="piRoamProtocols.options"
          :oauth-options="oauthOptions"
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

    <AgentPromptCard agent="pi-roam" class="mt-5" @draft-state="promptState = $event" @saved="markSharedCreated" />
    <ClientDirtySaveBar
      :target="saveScope"
      :dirty="!!saveScope"
      :saving="savingProvider"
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

import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, onMounted, ref } from 'vue'
import AgentConfigHeader from '@/features/clients/components/AgentConfigHeader.vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import AgentPromptCard from '@/features/clients/components/AgentPromptCard.vue'
import PiAgentProviderEditor from '@/features/clients/components/PiAgentProviderEditor.vue'
import PiConfigTabs from '@/features/clients/components/PiConfigTabs.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { type ApiError, apiErrorText } from '@/shared/services/http'
import type { ApiTab, PiRoamStatus } from '@/types'
import { clientConfigApi } from '@/api/clients'
import {
  thinkingLevelsList,
  newModelDraft,
  toEditableModel,
  toProviderObj,
  type EditableProvider
} from '@/features/clients/utils/piAgentDraft'
import { usePiProviderDrafts } from '@/features/clients/composables/usePiProviderDrafts'
import { usePiProviderProbe } from '@/features/clients/composables/usePiProviderProbe'
import { useDirectChannelFill, useProxyProtocolPick } from '@/features/clients/composables/useProxyProtocolPick'
import { useProxyModelImport } from '@/features/clients/composables/useProxyModelImport'
import type { ClientSaveResult } from '@/features/clients/composables/useClientConfig'
import { buildPiAgentModel } from '@/features/clients/utils/proxyModelImport'
import { piProtocols, piRoamProtocols } from '@/features/clients/utils/clientProtocols'

const { askConfirm, dialog: confirmDialog } = useConfirm()
const loaded = ref(false)
const reloadRequired = ref(false)
const promptState = ref({ dirty: false, busy: false })
const loading = ref(false)
const disabled = ref(false)
const loadError = ref('')
const notice = ref({ visible: false, type: 'success' as 'success' | 'error' | 'warning', message: '' })
const status = ref<PiRoamStatus | null>(null)
const selectedInstance = ref('')

const oauthOptions = [{ title: 'Radius', value: 'radius' }]

const instanceItems = computed(() =>
  (status.value?.instances ?? []).map(item => ({
    title: item.name === status.value?.defaultInstance ? `${item.name}（默认）` : item.name,
    value: item.name
  }))
)
const selectedInstanceStatus = computed(() =>
  status.value?.instances.find(item => item.name === selectedInstance.value)
)

function markInstanceWritten() {
  const item = selectedInstanceStatus.value
  if (!item) return
  item.exists = true
  item.modelsExists = true
}

function markSharedCreated() {
  if (status.value) status.value.sharedExists = true
}

const {
  providers,
  providerList,
  dirtyProviders,
  selectedProviderId,
  selectedProvider,
  selectedBaseline,
  selectedDirty,
  loadProviders,
  addProvider,
  removeDraft,
  discardSelected,
  markWritten,
  refreshProvider
} = usePiProviderDrafts()
const providersDirty = computed(() => !!dirtyProviders.value.length)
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
const { importing, importModels } = useProxyModelImport(
  message => {
    notice.value = { visible: true, type: 'success', message }
  },
  (error, fallback) => handleApiError(error, fallback)
)
const editorBusy = computed(
  () =>
    savingProvider.value ||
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
    selectedInstanceStatus.value?.writable === false
)
const notify = (message: string, type: 'success' | 'error' | 'warning' = 'success') => {
  notice.value = { visible: true, type, message }
}

const providerLabel = (provider: EditableProvider) => `供应商 ${provider.id || provider.name || '未命名'}`
const saveScope = computed(() =>
  selectedDirty.value && selectedProvider.value ? providerLabel(selectedProvider.value) : ''
)
const dirtyLabels = computed(() =>
  [...dirtyProviders.value.map(providerLabel), promptState.value.dirty && '提示词（单独保存）'].filter(Boolean)
)

function discardSelection() {
  if (reloadRequired.value) return requestReload()
  askConfirm({
    title: '放弃选中的修改？',
    message: `将放弃${saveScope.value}的修改，保留其他供应商和提示词草稿。`,
    confirmText: '放弃修改',
    action: () => {
      discardSelected()
    }
  })
}

function requestReload() {
  if (!providersDirty.value) return loadAll()
  askConfirm({
    title: '重新读取 Pi Roam 配置？',
    message: '将放弃当前实例所有供应商修改。提示词草稿不受影响。',
    confirmText: '放弃并重读',
    action: async () => {
      await loadAll()
    }
  })
}

function requestInstanceChange(next: unknown) {
  if (typeof next !== 'string' || !next || next === selectedInstance.value) return
  if (loading.value || editorBusy.value || deleteProviderDialog.value) return
  if (!providersDirty.value) {
    void switchInstance(next)
    return
  }
  askConfirm({
    title: '切换 Pi Roam 实例？',
    message: `将放弃实例 ${selectedInstance.value} 未保存的供应商修改。提示词草稿不受影响。`,
    confirmText: '放弃并切换',
    action: () => switchInstance(next)
  })
}

async function switchInstance(instance: string) {
  if (loading.value || editorBusy.value || deleteProviderDialog.value) return
  await runWithBusy(
    loading,
    async () => {
      const result = await clientConfigApi.getPiRoamProviders(instance)
      // 读成功后一起切换目标、修订与草稿，失败时保留原实例。
      selectedInstance.value = instance
      providersRevision.value = result.revision
      loadProviders(result.providers)
      loaded.value = true
      reloadRequired.value = false
      loadError.value = ''
      notice.value.visible = false
    },
    error => {
      loadError.value = handleApiError(error, '加载 Pi Roam 供应商失败')
    }
  )
}

async function saveChanges() {
  if (actionBlocked.value || reloadRequired.value) return
  await saveSelectedProvider()
}

const isExistingProvider = computed(() => Boolean(selectedProvider.value?.persisted))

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

const selectProvider = (id: string) => {
  selectedProviderId.value = id
}

const addModel = () => {
  selectedProvider.value?.models.push(newModelDraft(''))
}

function importProxyModelsToProvider() {
  if (editorBusy.value || loading.value) return
  return importModels(selectedProvider.value, quickPickType.value, (id, defaults) =>
    toEditableModel({ ...buildPiAgentModel(id, defaults), thinkingLevelMap: { minimal: null, low: null } })
  )
}

const removeModel = (index: number) => {
  if (!selectedProvider.value) return
  selectedProvider.value.models.splice(index, 1)
}

const saveSelectedProvider = async (): Promise<ClientSaveResult> => {
  const provider = selectedProvider.value
  const instance = selectedInstance.value
  if (!provider || !instance || actionBlocked.value || reloadRequired.value) return 'blocked'
  let written = false
  const result = await runWithBusy(
    savingProvider,
    async () => {
      const id = provider.persisted ? provider.id : provider.id.trim().replace(/^\/+|\/+$/g, '')
      if (!id.trim()) throw new Error('供应商标识不能为空')
      if (providers.value.some(p => p.id === id && p.localId !== provider.localId)) {
        throw new Error(`供应商 ${id} 已存在`)
      }
      const request = { revision: providersRevision.value, provider: toProviderObj(provider) }
      const result = provider.persisted
        ? await clientConfigApi.updatePiRoamProvider(instance, id, request)
        : await clientConfigApi.createPiRoamProvider(instance, { ...request, id })
      written = true
      markInstanceWritten()
      notify(`已${provider.persisted ? '更新' : '创建'}供应商 ${id}`)
      provider.id = id
      markWritten(provider)
      const refreshed = await clientConfigApi.getPiRoamProviders(instance)
      // 本次只回填一个供应商，其他草稿不能借用外部修改后的整文件修订。
      if (!result.revision || refreshed.revision !== result.revision) {
        throw new Error('配置版本已变化，请刷新后核对其他供应商')
      }
      const saved = refreshed.providers.find(p => p.id === id)
      if (!saved) throw new Error(`保存后未找到供应商 ${id}`)
      refreshProvider(provider.localId, saved)
      providersRevision.value = result.revision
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
  const instance = selectedInstance.value
  if (!provider || !instance || deletingProvider.value) return
  return runWithBusy(
    deletingProvider,
    async () => {
      if (provider.persisted) {
        const result = await clientConfigApi.deletePiRoamProvider(instance, provider.id, provider.revision)
        providersRevision.value = result.revision
      }
      removeDraft(provider.localId)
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

// ---- 通用 ----
const handleApiError = (error: unknown, fallback: string) => {
  const apiError = error as ApiError
  if (apiError?.status === 403) {
    disabled.value = true
    notice.value = { visible: true, type: 'error', message: apiError.message || 'Pi Roam 配置管理未启用' }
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
    message: apiErrorText(error, fallback)
  }
  return notice.value.message
}

const { testing, discovering, testProvider, discoverModels } = usePiProviderProbe({
  selectedProvider,
  service: {
    test: (id, payload) => clientConfigApi.testPiRoamProvider(selectedInstance.value, id, payload),
    discover: (id, payload) => clientConfigApi.discoverPiRoamModels(selectedInstance.value, id, payload)
  },
  blocked: () => actionBlocked.value,
  notify,
  handleApiError
})

const loadAll = () => {
  if (editorBusy.value || loading.value || deleteProviderDialog.value) return
  loadError.value = ''
  return runWithBusy(
    loading,
    async () => {
      const nextStatus = await clientConfigApi.getPiRoamStatus()
      const targetInstance = nextStatus.instances.some(item => item.name === selectedInstance.value)
        ? selectedInstance.value
        : (nextStatus.instances.find(item => item.name === nextStatus.defaultInstance)?.name ??
          nextStatus.instances[0]?.name ??
          nextStatus.defaultInstance)
      const result = await clientConfigApi.getPiRoamProviders(targetInstance)
      status.value = nextStatus
      selectedInstance.value = targetInstance
      disabled.value = false
      providersRevision.value = result.revision
      loadProviders(result.providers)
      loaded.value = true
      reloadRequired.value = false
      loadError.value = ''
      notice.value.visible = false
    },
    error => {
      loadError.value = handleApiError(error, '加载 Pi Roam 配置失败')
    }
  )
}

onMounted(() => loadAll())
</script>
