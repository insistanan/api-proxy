<template>
  <AgentConfigPage
    title="OpenCode 配置"
    tool="opencode"
    prompt-agent="opencode"
    class="opencode-page"
    :editor="editor"
    @save="saveConfig"
  >
    <fieldset
      :disabled="editorBusy || reloadRequired"
      :inert="editorBusy || reloadRequired"
      class="agent-config-editor"
    >
      <AgentConfigLocation :label="config?.exists ? '当前配置文件' : '首次保存将创建配置文件'" :path="config?.path">
        <UiBadge v-if="config" size="x-small" label>{{ formatBadge }}</UiBadge>
        <UiBadge v-if="config?.jsonc" size="x-small" label>JSONC 将在保存后规范化为 JSON</UiBadge>
      </AgentConfigLocation>

      <AgentProviderLayout
        :selected="selectedProviderId"
        :providers="providerList"
        :editing="!!selectedProvider"
        @select="selectedProviderId = $event"
        @add="addProvider"
      >
        <AgentProviderCard
          v-if="selectedProvider"
          :title="selectedProvider.name || '新提供商'"
          @remove="removeProvider(selectedProvider.id)"
        >
          <p
            v-if="fieldError && fieldError.provider === selectedProvider.id"
            role="alert"
            class="mb-3 text-sm text-destructive"
          >
            {{ fieldError.message }}
          </p>
          <ProxyProtocolPicker
            v-model="quickPickType"
            :provider-id="selectedProviderId"
            :current-protocol="currentConversationProtocol"
            :disabled="editorBusy || reloadRequired"
            @select-channel="applyDirectChannel"
          />

          <div class="grid grid-cols-12 gap-4">
            <UiInput
              v-model.trim="selectedProvider.id"
              class="min-w-0 col-span-12 sm:col-span-6"
              label="提供商标识"
              density="comfortable"
              :disabled="providerIdInUse"
              @update:model-value="selectedProviderId = $event"
            />
            <UiInput
              v-model.trim="selectedProvider.name"
              class="min-w-0 col-span-12 sm:col-span-6"
              label="显示名称"
              density="comfortable"
              placeholder="例如 DeepSeek"
            />
            <UiSelect
              v-model="selectedProvider.protocol"
              class="min-w-0 col-span-12 sm:col-span-6"
              label="协议"
              :items="protocols"
              item-title="title"
              item-value="value"
              @update:model-value="applyProtocolNpm(selectedProvider)"
            />
            <p v-if="selectedProvider.protocol !== 'custom'" class="col-span-12 self-center text-sm sm:col-span-6">
              AI SDK <code>{{ selectedProvider.npm }}</code>
            </p>
            <div v-else class="min-w-0 col-span-12 sm:col-span-6">
              <UiInput
                v-model.trim="selectedProvider.npm"
                label="AI SDK 包"
                density="comfortable"
                placeholder="例如 @ai-sdk/provider"
              />
            </div>
            <div class="min-w-0 col-span-12">
              <UiInput
                v-model.trim="selectedProvider.baseUrl"
                label="Base URL"
                density="comfortable"
                placeholder="例如 http://127.0.0.1:8080/v1"
              />
            </div>
            <AgentCredentialInput
              v-model="selectedProvider.apiKey"
              class="min-w-0 col-span-12"
              :present="selectedProvider.apiKeyPresent"
              :action="selectedProvider.apiKeyAction"
              :masked="selectedProvider.apiKeyMasked"
              placeholder="可直接填写，也可使用 {env:VARIABLE}"
              clearable
              @update:model-value="onAPIKeyInput(selectedProvider)"
              @clear="clearAPIKey(selectedProvider)"
            />
          </div>

          <UiAccordion class="mt-2">
            <UiAccordionItem :title="advancedChanged ? '请求头与高级提供商选项 · 未保存' : '请求头与高级提供商选项'">
              <div class="px-4 pb-4">
                <div class="grid grid-cols-12 gap-4">
                  <div class="min-w-0 col-span-12 md:col-span-6">
                    <JsonPreviewTrigger :data="selectedProvider.headersText" title="OpenCode 请求头"
                      ><UiTextarea
                        v-model="selectedProvider.headersText"
                        label="请求头 JSON"
                        rows="5"
                        auto-grow
                        placeholder='{&#10;  "X-Custom-Header": "value"&#10;}'
                    /></JsonPreviewTrigger>
                  </div>
                  <div class="min-w-0 col-span-12 md:col-span-6">
                    <JsonPreviewTrigger :data="selectedProvider.optionsText" title="OpenCode 提供商选项"
                      ><UiTextarea
                        v-model="selectedProvider.optionsText"
                        label="高级 provider options JSON"
                        rows="5"
                        auto-grow
                        placeholder='{&#10;  "timeout": 600000&#10;}'
                    /></JsonPreviewTrigger>
                  </div>
                </div>
              </div>
            </UiAccordionItem>
          </UiAccordion>

          <AgentProviderModels
            :target="selectedProvider.id || selectedProvider.name || '新提供商'"
            :can-import="Boolean(quickPickType)"
            :models="selectedProvider.models"
            :baseline="modelBaselines[selectedProvider.id]"
            :model-id="model => model.key"
            :model-key="model => model.localId"
            empty-title="添加至少一个模型后，它才会出现在 OpenCode 的模型列表。"
            @add="addModel(selectedProvider)"
            @remove="model => selectedProvider && removeModel(selectedProvider, model.localId)"
            @import="importProxyModelsToProvider"
          >
            <template #default="{ model }">
              <OpenCodeModelFields
                :model-value="model"
                :show-signature="config?.writeFormat === 'v2' && selectedProvider.protocol === 'messages'"
              />
            </template>
          </AgentProviderModels>
        </AgentProviderCard>
      </AgentProviderLayout>
    </fieldset>
    <template #dialogs>
      <ConfirmDialog v-bind="confirmDialog" />
    </template>
  </AgentConfigPage>
</template>

<script setup lang="ts">
import AgentCredentialInput from '@/features/clients/components/AgentCredentialInput.vue'
import AgentConfigPage from '@/features/clients/components/AgentConfigPage.vue'
import AgentProviderModels from '@/features/clients/components/AgentProviderModels.vue'
import AgentProviderCard from '@/features/clients/components/AgentProviderCard.vue'
import AgentProviderLayout from '@/features/clients/components/AgentProviderLayout.vue'
import { useClientConfig } from '@/features/clients/composables/useClientConfig'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import { computed, ref, toRaw } from 'vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import type { OpenCodeConfig, OpenCodeProtocol, ApiTab } from '@/types'
import { clientConfigApi } from '@/api/clients'
import ProxyProtocolPicker from '@/features/clients/components/ProxyProtocolPicker.vue'
import { useDirectChannelFill, useProxyProtocolPick } from '@/features/clients/composables/useProxyProtocolPick'
import { useProxyModelImport } from '@/features/clients/composables/useProxyModelImport'
import { clearProviderAPIKey as clearAPIKey } from '@/features/clients/composables/useCredentialDraft'
import { buildOpenCodeModel } from '@/features/clients/utils/proxyModelImport'
import type { ConversationProtocol } from '@/features/channels'
import { PROTOCOL_DEFAULTS } from '@/features/clients/utils/protocolDefaults'
import { conversationProtocolFor } from '@/features/clients/utils/clientProtocols'
import { useConfirm } from '@/shared/composables/useConfirm'
import OpenCodeModelFields from '@/features/clients/components/OpenCodeModelFields.vue'
import { draftJSON } from '@/features/clients/utils/providerDraft'
import {
  newModelDraft,
  toEditableProvider,
  prepareProvider,
  type EditableModel,
  type EditableProvider
} from '@/features/clients/utils/openCodeDraft'

const { askConfirm, dialog: confirmDialog } = useConfirm()

const protocols: Array<{ title: string; value: OpenCodeProtocol }> = [
  { title: 'Chat Completions', value: 'chat' },
  { title: 'Responses', value: 'responses' },
  { title: 'Messages', value: 'messages' },
  { title: 'Gemini', value: 'gemini' },
  { title: '自定义 SDK', value: 'custom' }
]

const { importing, importModels } = useProxyModelImport()
// 写入格式由后端按已安装的 OpenCode 主版本决定；文件代际与写入代际不同时提示迁移。
const formatName = (format: OpenCodeConfig['format']) => (format === 'v2' ? 'V2' : 'V1')
const formatBadge = computed(() => {
  const current = config.value
  if (!current) return ''
  if (current.format === current.writeFormat) {
    return current.writeFormat === 'v2' ? 'V2 原生格式' : 'V1 兼容格式'
  }
  return `当前 ${formatName(current.format)} · 保存为 ${formatName(current.writeFormat)}`
})
const providers = ref<EditableProvider[]>([])
const selectedProviderId = ref('')
const providerList = computed(() =>
  providers.value.map(({ id, name, protocol }) => ({
    key: id,
    id,
    title: name || id,
    badge: { color: protocolColor(protocol), text: protocolLabel(protocol) }
  }))
)

const applyProtocol = (type: ApiTab, baseUrl: string) => {
  const provider = selectedProvider.value
  if (!provider || editorBusy.value || reloadRequired.value) return

  // AI SDK 在 baseURL 后直接追加资源路径，需在这里补齐对应协议的版本前缀。
  const root = baseUrl.replace(/\/+$/, '').replace(/\/v1(?:beta)?$/, '')
  provider.protocol = conversationProtocolFor(type)
  applyProtocolNpm(provider)
  provider.baseUrl = `${root}/${type === 'gemini' ? 'v1beta' : 'v1'}`
}

const { selectedType: quickPickType, loading: protocolLoading } = useProxyProtocolPick(
  selectedProviderId,
  applyProtocol
)

const selectedProvider = computed(
  () => providers.value.find(provider => provider.id === selectedProviderId.value) ?? null
)
const currentConversationProtocol = computed<ConversationProtocol | null>(() => {
  const protocol = selectedProvider.value?.protocol
  return protocol && protocol !== 'custom' ? protocol : null
})

const applyDirectChannel = useDirectChannelFill(
  'opencode',
  () => !selectedProvider.value || editorBusy.value || reloadRequired.value,
  ({ protocol, baseUrl, apiKey }) => {
    const provider = selectedProvider.value!
    provider.protocol = conversationProtocolFor(protocol)
    applyProtocolNpm(provider)
    provider.baseUrl = baseUrl
    provider.apiKey = apiKey
    onAPIKeyInput(provider)
  }
)
const providerIdInUse = computed(() =>
  Boolean(
    selectedProvider.value && config.value?.providers.some(provider => provider.id === selectedProvider.value?.id)
  )
)
const modelBaselines = ref<Record<string, EditableModel[]>>({})
const editor = useClientConfig({
  read: clientConfigApi.getOpenCodeConfig,
  draft: () => providers.value,
  otherBusy: () => importing.value || protocolLoading.value,
  loadError: '加载 OpenCode 配置失败',
  reloadWarning: error =>
    `配置已保存，但刷新失败: ${error instanceof Error ? error.message : '未知错误'}。请刷新查看实际状态，请勿重复提交`,
  apply(loaded) {
    const selectedId = selectedProviderId.value
    providers.value = loaded.providers.map(toEditableProvider)
    modelBaselines.value = Object.fromEntries(
      providers.value.map(item => [item.id, structuredClone(toRaw(item.models))])
    )
    selectedProviderId.value = providers.value.some(provider => provider.id === selectedId)
      ? selectedId
      : (providers.value[0]?.id ?? '')
  }
})
const { settings: config, busy: editorBusy, reloadRequired, save } = editor
const advancedChanged = computed(() => {
  const provider = selectedProvider.value
  if (!provider) return false
  const saved = config.value?.providers.find(item => item.id === provider.id)
  return (
    provider.headersText !== draftJSON(saved?.headers ?? {}) || provider.optionsText !== draftJSON(saved?.options ?? {})
  )
})

const addProvider = () => {
  let index = providers.value.length + 1
  let id = `provider-${index}`
  while (providers.value.some(provider => provider.id === id)) {
    index += 1
    id = `provider-${index}`
  }
  providers.value.push({
    id,
    name: '',
    protocol: 'chat',
    npm: '@ai-sdk/openai-compatible',
    baseUrl: '',
    apiKeyMasked: '',
    apiKeyPresent: false,
    apiKey: '',
    apiKeyAction: 'keep',
    headersText: '',
    optionsText: '',
    models: []
  })
  selectedProviderId.value = id
}

const removeProvider = (id: string) => {
  const provider = providers.value.find(item => item.id === id)
  if (!provider) return
  askConfirm({
    message: `删除提供商“${provider.name || provider.id}”及其模型？`,
    confirmText: '删除',
    action: () => {
      providers.value = providers.value.filter(item => item !== provider)
      selectedProviderId.value = providers.value[0]?.id ?? ''
    }
  })
}

const addModel = (provider: EditableProvider) => {
  provider.models.push(newModelDraft(buildOpenCodeModel('', PROTOCOL_DEFAULTS.chat), false))
}

function importProxyModelsToProvider() {
  if (editorBusy.value || reloadRequired.value) return
  return importModels(selectedProvider.value, quickPickType.value, (id, defaults) =>
    newModelDraft(buildOpenCodeModel(id, defaults), true)
  )
}

const removeModel = (provider: EditableProvider, localId: string) => {
  provider.models = provider.models.filter(model => model.localId !== localId)
}

const applyProtocolNpm = (provider: EditableProvider) => {
  const npm: Record<Exclude<OpenCodeProtocol, 'custom'>, string> = {
    chat: '@ai-sdk/openai-compatible',
    responses: '@ai-sdk/openai',
    messages: '@ai-sdk/anthropic',
    gemini: '@ai-sdk/google'
  }
  if (provider.protocol === 'custom') return
  const saved = config.value?.providers.find(item => item.id === provider.id)
  if (saved?.protocol === provider.protocol && saved.npm === provider.npm) return
  provider.npm = npm[provider.protocol]
}

const protocolLabel = (protocol: OpenCodeProtocol) =>
  protocols.find(item => item.value === protocol)?.title ?? '自定义 SDK'
const protocolColor = (protocol: OpenCodeProtocol) =>
  ({ chat: 'info', responses: 'primary', messages: 'success', gemini: 'deep-purple', custom: 'warning' })[protocol]

const onAPIKeyInput = (provider: EditableProvider) => {
  if (provider.apiKey) provider.apiKeyAction = 'replace'
  else if (provider.apiKeyAction !== 'remove') provider.apiKeyAction = 'keep'
}

const fieldError = ref<{ provider: string; message: string }>()
const saveConfig = () =>
  save(async current => {
    fieldError.value = undefined
    const prepared = providers.value.map(provider => {
      try {
        if (!provider.id.trim()) throw new Error('请填写提供商标识')
        if (provider.protocol === 'custom' && !provider.npm.trim()) throw new Error('请填写 AI SDK 包')
        return prepareProvider(provider, current.writeFormat)
      } catch (error) {
        selectedProviderId.value = provider.id
        const message = error instanceof Error ? error.message : String(error)
        fieldError.value = { provider: provider.id, message }
        throw new Error(`${provider.name || provider.id || '新提供商'} · ${message}`)
      }
    })
    const payload = { providers: prepared, revision: current.revision }
    const response = await clientConfigApi.saveOpenCodeConfig(payload)
    current.revision = response.revision
    return `OpenCode 配置已保存到 ${response.path}`
  })
</script>
