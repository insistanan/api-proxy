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
              <div class="grid grid-cols-12 gap-4">
                <UiInput
                  v-model.trim="model.key"
                  class="min-w-0 col-span-12 sm:col-span-6"
                  label="模型标识"
                  density="comfortable"
                  placeholder="例如 deepseek-v4-pro"
                />
                <UiInput
                  v-model.trim="model.name"
                  class="min-w-0 col-span-12 sm:col-span-6"
                  label="显示名称"
                  density="comfortable"
                  placeholder="例如 DeepSeek V4 Pro"
                />
                <UiInput
                  v-model.trim="model.apiModelId"
                  class="min-w-0 col-span-12"
                  label="上游模型 ID（可选）"
                  density="comfortable"
                  placeholder="留空时使用模型标识；用于上游名称与 OpenCode 名称不同的情况"
                />
                <UiInput
                  v-model.number="model.contextLimit"
                  class="min-w-0 col-span-12 sm:col-span-4"
                  label="上下文长度"
                  type="number"
                  min="0"
                  density="comfortable"
                />
                <UiInput
                  v-model.number="model.inputLimit"
                  class="min-w-0 col-span-12 sm:col-span-4"
                  label="最大输入 Token"
                  type="number"
                  min="0"
                  density="comfortable"
                />
                <UiInput
                  v-model.number="model.outputLimit"
                  class="min-w-0 col-span-12 sm:col-span-4"
                  label="最大输出 Token"
                  type="number"
                  min="0"
                  density="comfortable"
                />
                <div class="min-w-0 col-span-12 flex items-center">
                  <UiSwitch v-model="model.supportsImage" label="支持图片输入（识图）" />
                  <!-- V1 写入 options.attachment/modalities，V2 写入 capabilities.input/output；本项目有图片理解层兜底 -->
                </div>
              </div>

              <div
                v-if="config?.writeFormat === 'v2' && selectedProvider.protocol === 'messages'"
                class="mt-3 flex flex-wrap items-center gap-3"
              >
                <UiSelect
                  v-model="model.thinkingSignature"
                  label="历史思考签名"
                  :items="signatureOptions"
                  class="w-full sm:max-w-60"
                />
                <span class="text-xs text-muted-foreground"
                  >跟随客户端会沿用提供商设置或自动判断。仅当该模型的所有候选渠道都接受无签名思考时，才允许回传。</span
                >
              </div>

              <!-- 思考等级：V2 写 variants 数组与模型 settings.reasoningEffort，读取时兼容 V1 的 variants 对象 -->
              <div class="variants-section mt-4">
                <div class="flex items-center justify-between mb-2">
                  <div>
                    <div class="text-sm font-medium font-bold">思考等级 Variants</div>
                    <!-- 开启后可在 OpenCode TUI 中按 Ctrl+T 切换思考等级 -->
                  </div>
                  <UiSwitch v-model="model.variantsEnabled" aria-label="启用思考等级" />
                </div>
                <div class="flex flex-wrap items-center gap-3 mb-3">
                  <UiSelect
                    v-model="model.defaultReasoningEffort"
                    label="默认思考等级"
                    :items="defaultReasoningEfforts"
                    item-title="title"
                    item-value="value"
                    style="max-width: 240px"
                  />
                  <span class="text-xs text-muted-foreground"
                    >V2 写入 variants 数组与 settings.reasoningEffort；保存格式跟随已安装的 OpenCode 主版本</span
                  >
                </div>
                <Transition name="ui-expand">
                  <div v-show="model.variantsEnabled" class="variants-list pl-1">
                    <div
                      v-for="(variant, vi) in model.variants"
                      :key="vi"
                      class="variant-row flex items-center gap-2 mb-2"
                    >
                      <UiCheckbox
                        v-model="variant.enabled"
                        :aria-label="'启用变体 ' + (variant.name || vi + 1)"
                        density="compact"
                        hide-details
                        class="grow-0"
                      />
                      <UiInput
                        v-model.trim="variant.name"
                        label="变体名称"
                        density="compact"
                        hide-details
                        style="max-width: 160px"
                        placeholder="high"
                      />
                      <UiSelect
                        v-model="variant.reasoningEffort"
                        label="reasoningEffort"
                        :items="reasoningEfforts"
                        item-title="title"
                        item-value="value"
                        style="max-width: 200px"
                      />
                      <UiButton
                        icon="mdi-delete"
                        :aria-label="'删除变体 ' + (variant.name || vi + 1)"
                        size="x-small"
                        variant="text"
                        @click="model.variants.splice(vi, 1)"
                      />
                    </div>
                    <UiButton
                      size="small"
                      variant="tonal"
                      prepend-icon="mdi-plus"
                      @click="model.variants.push({ name: '', reasoningEffort: 'medium', enabled: true })"
                      >添加变体</UiButton
                    >
                  </div>
                </Transition>
              </div>

              <div class="min-w-0 col-span-12 p-0 mt-4">
                <JsonPreviewTrigger :data="model.optionsText" title="OpenCode 模型选项"
                  ><UiTextarea
                    v-model="model.optionsText"
                    label="模型高级 options JSON"
                    rows="3"
                    auto-grow
                    placeholder='{ "key": "value" }'
                /></JsonPreviewTrigger>
              </div>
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
import UiButton from '@/shared/ui/button/Button.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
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
import type {
  OpenCodeConfig,
  OpenCodeProtocol,
  OpenCodeProvider,
  OpenCodeModel,
  OpenCodeVariant,
  SaveOpenCodeProvider,
  ApiTab
} from '@/types'
import { clientConfigApi } from '@/api/clients'
import ProxyProtocolPicker from '@/features/clients/components/ProxyProtocolPicker.vue'
import { useDirectChannelFill, useProxyProtocolPick } from '@/features/clients/composables/useProxyProtocolPick'
import { useProxyModelImport } from '@/features/clients/composables/useProxyModelImport'
import { clearProviderAPIKey as clearAPIKey } from '@/features/clients/composables/useCredentialDraft'
import { buildOpenCodeModel } from '@/features/clients/utils/proxyModelImport'
import { optionalModelLimit } from '@/features/clients/utils/modelLimit'
import type { ConversationProtocol } from '@/features/channels'
import { PROTOCOL_DEFAULTS } from '@/features/clients/utils/protocolDefaults'
import { conversationProtocolFor } from '@/features/clients/utils/clientProtocols'
import { parseJSONObject } from '@/shared/utils/parseJSONObject'
import { useConfirm } from '@/shared/composables/useConfirm'

const { askConfirm, dialog: confirmDialog } = useConfirm()

interface EditableVariant extends OpenCodeVariant {
  name: string
  enabled: boolean
}

interface EditableModel extends Omit<OpenCodeModel, 'options' | 'variants'> {
  localId: string
  variantsEnabled: boolean
  variants: EditableVariant[]
  supportsImage: boolean
  optionsText: string
}

interface EditableProvider extends Omit<OpenCodeProvider, 'headers' | 'options' | 'models'> {
  apiKey: string
  apiKeyAction: SaveOpenCodeProvider['apiKeyAction']
  headersText: string
  optionsText: string
  models: EditableModel[]
}

const protocols: Array<{ title: string; value: OpenCodeProtocol }> = [
  { title: 'Chat Completions', value: 'chat' },
  { title: 'Responses', value: 'responses' },
  { title: 'Messages', value: 'messages' },
  { title: 'Gemini', value: 'gemini' },
  { title: '自定义 SDK', value: 'custom' }
]

const reasoningEfforts = [
  { title: '不启用推理', value: 'none' },
  { title: '低', value: 'low' },
  { title: '中', value: 'medium' },
  { title: '高', value: 'high' },
  { title: '超高', value: 'xhigh' },
  { title: '最高', value: 'max' }
]

const signatureOptions = [
  { title: '跟随客户端', value: 'inherit' },
  { title: '允许无签名思考', value: 'allow' },
  { title: '要求签名', value: 'require' }
]
// 默认思考等级可以为空，表示沿用模型自身的默认设置。
const defaultReasoningEfforts = [{ title: '不设置（跟随模型默认）', value: '' }, ...reasoningEfforts]

// 思考等级从低到高的标准排序，用于加载后端配置时保证 variants 显示顺序一致
const reasoningEffortOrder = reasoningEfforts.map(effort => effort.value)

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
const localID = () => `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`

const stringifyJSON = (value: Record<string, unknown>) =>
  Object.keys(value).length ? JSON.stringify(value, null, 2) : ''

// 从后端 options 推断识图开关状态（attachment 为 false 或 modalities.input 不含 image 视为关闭；
// V2 的 capabilities 已由后端映射为同样的字段）
const detectSupportsImage = (options: Record<string, unknown>): boolean => {
  if (options.attachment === false) return false
  const modalities = options.modalities as { input?: string[] } | undefined
  if (modalities?.input && Array.isArray(modalities.input)) {
    return modalities.input.includes('image')
  }
  // 后端 applyOpenCodeImageDefaults 默认给 true + [text,image]，未显式关闭时视为开
  return true
}

const toEditableProvider = (provider: OpenCodeProvider): EditableProvider => ({
  ...provider,
  apiKey: '',
  apiKeyAction: 'keep',
  headersText: stringifyJSON(provider.headers),
  optionsText: stringifyJSON(provider.options),
  models: provider.models.map(model => {
    const options = { ...model.options }
    delete options.reasoningEffort
    const supportsImage = detectSupportsImage(options)
    // 识图字段从 options 中剥离，由专门开关管理
    delete options.attachment
    delete options.modalities
    const rawVariants = model.variants ?? {}
    const variantNames = Object.keys(rawVariants).sort((a, b) => {
      const indexA = reasoningEffortOrder.indexOf(a)
      const indexB = reasoningEffortOrder.indexOf(b)
      // 自定义等级排在已知等级之后，再按名称排序。
      if (indexA === -1 && indexB === -1) return a.localeCompare(b)
      if (indexA === -1) return 1
      if (indexB === -1) return -1
      return indexA - indexB
    })
    // 默认思考等级由后端单独映射：V2 取 models.<id>.settings.reasoningEffort，V1 取 options.reasoningEffort。
    const variantsEnabled = variantNames.length > 0
    const variants = variantNames.length
      ? variantNames.map(name => ({
          name,
          reasoningEffort: rawVariants[name]?.reasoningEffort ?? 'high',
          enabled: true
        }))
      : reasoningEffortOrder.map(name => ({
          name,
          reasoningEffort: name,
          enabled: !model.defaultReasoningEffort || name === model.defaultReasoningEffort
        }))
    return {
      ...model,
      thinkingSignature: model.thinkingSignature ?? ('inherit' as const),
      localId: localID(),
      variantsEnabled,
      variants,
      supportsImage,
      optionsText: stringifyJSON(options)
    }
  })
})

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
    provider.headersText !== stringifyJSON(saved?.headers ?? {}) ||
    provider.optionsText !== stringifyJSON(saved?.options ?? {})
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

const newModelDraft = (model: ReturnType<typeof buildOpenCodeModel>, variantsEnabled: boolean): EditableModel => ({
  ...model,
  localId: localID(),
  defaultReasoningEffort: '',
  thinkingSignature: 'inherit',
  variantsEnabled,
  variants: Object.entries(model.variants).map(([name, variant]) => ({
    name,
    reasoningEffort: variant.reasoningEffort,
    enabled: true
  })),
  optionsText: ''
})

const addModel = (provider: EditableProvider) => {
  provider.models.push(newModelDraft(buildOpenCodeModel('', PROTOCOL_DEFAULTS.chat), false))
}

// 一键导入本代理模型（按所选协议分组，导入即替换）
const importProxyModelsToProvider = () => {
  const provider = selectedProvider.value
  const type = quickPickType.value
  if (!provider || !type || editorBusy.value || reloadRequired.value) return
  return importModels(type, buildOpenCodeModel, models => {
    provider.models = models.map(model => newModelDraft(model, true))
  })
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

const prepareProvider = (provider: EditableProvider): SaveOpenCodeProvider => {
  const headers = parseJSONObject(provider.headersText, `提供商 ${provider.id} 的请求头`)
  if (Object.values(headers).some(value => typeof value !== 'string'))
    throw new Error(`提供商 ${provider.id} 的请求头值必须是字符串`)
  return {
    id: provider.id.trim(),
    name: provider.name.trim(),
    protocol: provider.protocol,
    npm: provider.npm.trim(),
    baseUrl: provider.baseUrl.trim(),
    apiKeyAction: provider.apiKeyAction,
    apiKey: provider.apiKey,
    headers: headers as Record<string, string>,
    options: parseJSONObject(provider.optionsText, `提供商 ${provider.id} 的高级选项`),
    models: provider.models.map(model => {
      const options = parseJSONObject(model.optionsText, `模型 ${model.key || '新模型'} 的高级选项`)
      // 识图开关写回 options（与后端 applyOpenCodeImageDefaults 字段对齐）
      if (model.supportsImage) {
        options.attachment = true
        options.modalities = { input: ['text', 'image'], output: ['text'] }
      } else {
        options.attachment = false
      }
      // variants
      const variants: Record<string, OpenCodeVariant> = {}
      if (model.variantsEnabled) {
        const enabledVariants = model.variants.filter(v => v.enabled && v.name.trim())
        if (enabledVariants.length === 0)
          throw new Error(`模型 ${model.key || '新模型'} 开启了 Variants 但未启用任何变体`)
        for (const v of enabledVariants) {
          variants[v.name.trim()] = { reasoningEffort: v.reasoningEffort }
        }
      }
      return {
        key: model.key.trim(),
        apiModelId: model.apiModelId.trim(),
        name: model.name.trim(),
        contextLimit: optionalModelLimit(model.contextLimit, '模型 ' + model.key + ' 的上下文窗口') ?? 0,
        inputLimit: optionalModelLimit(model.inputLimit, '模型 ' + model.key + ' 的最大输入') ?? 0,
        outputLimit: optionalModelLimit(model.outputLimit, '模型 ' + model.key + ' 的最大输出') ?? 0,
        defaultReasoningEffort: model.defaultReasoningEffort,
        thinkingSignature:
          config.value?.writeFormat === 'v2' && provider.protocol === 'messages' ? model.thinkingSignature : undefined,
        options,
        variants: model.variantsEnabled ? variants : {}
      }
    })
  }
}

const fieldError = ref<{ provider: string; message: string }>()
const saveConfig = () =>
  save(async current => {
    fieldError.value = undefined
    const prepared = providers.value.map(provider => {
      try {
        if (!provider.id.trim()) throw new Error('请填写提供商标识')
        if (provider.protocol === 'custom' && !provider.npm.trim()) throw new Error('请填写 AI SDK 包')
        return prepareProvider(provider)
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

<style scoped>
@reference "@/styles/index.css";

.variants-section {
  @apply [border:1px_solid_color-mix(in_srgb,_var(--foreground)_12%,_transparent)] rounded-control [padding:12px_16px];
}
.variant-row {
  @apply flex-wrap;
}
</style>
