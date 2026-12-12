<template>
  <AgentConfigPage title="DSH 配置" tool="dsh" prompt-agent="dsh" class="dsh-page" :editor="editor" :save-blocked="!settings?.writable" :extra-dirty="routeIdDraft !== selectedProviderKey" @save="saveSettings">
    <AgentConfigLocation
      :label="settings?.exists ? '当前配置文件' : '首次保存将创建配置文件'"
      :path="settings?.path"
    >
      <UiBadge v-if="settings?.writable" size="x-small" color="success" label>可写</UiBadge>
      <UiBadge v-else size="x-small" color="error" label>不可写</UiBadge>
    </AgentConfigLocation>

    <!-- 默认模型（置顶，方便快速选定启动模型） -->
    <UiCard :inert="editorBusy || reloadRequired" class="settings-card agent-config-panel mb-5">
      <div class="agent-config-panel-header">
        <div>
          <h2 class="agent-config-panel-title">默认模型</h2>
          <p class="agent-config-panel-subtitle">已保存 · {{ settings?.defaultModel ? settings.defaultModel.provider + ' / ' + settings.defaultModel.model : '未指定' }}</p>
          <p v-if="(settings?.defaultModel?.provider || '') !== defaultModelProvider || (settings?.defaultModel?.model || '') !== defaultModelModel" class="text-sm text-warning" role="status">
            待保存 · {{ defaultModelProvider && defaultModelModel ? defaultModelProvider + ' / ' + defaultModelModel : '清除默认模型' }}
          </p>
          <!-- 写入 settings.yaml 的 agent-default-model 字段；DSH 启动时自动选择该模型 -->
        </div>
      </div>
      <hr class="border-0 border-t border-border" />
      <div class="p-4 p-5">
        <div class="grid grid-cols-12 gap-4">
          <UiSelect
v-model="defaultModelProvider"
            class="min-w-0 col-span-12 sm:col-span-6"
            label="默认提供商"
            :items="providerKeys"
            clearable
          />
          <UiSelect
v-model="defaultModelModel"
            class="min-w-0 col-span-12 sm:col-span-6"
            label="默认模型"
            :items="defaultModelOptions"
            item-title="label"
            item-value="id"
            clearable
            :disabled="!defaultModelProvider"
          />
        </div>
      </div>
    </UiCard>

    <AgentProviderLayout :selected="selectedProviderKey" :providers="providerList" :inert="editorBusy || reloadRequired" :editing="!!selectedProvider" @select="selectedProviderKey = $event" @add="addProvider">
      <AgentProviderCard v-if="selectedProvider" :title="selectedProvider.displayName || selectedProviderKey || '新提供商'" @remove="removeProvider(selectedProviderKey)">
        <p v-if="routeIdDraft !== selectedProviderKey || !settings?.providers?.[selectedProviderKey]" role="status" class="mb-2 text-sm text-warning">
          待保存路由 · {{ routeIdDraft || selectedProviderKey }}
        </p>
        <ProxyProtocolPicker
          v-model="quickPickType"
          :provider-id="selectedProviderKey"
          :current-protocol="currentConversationProtocol"
          :disabled="editorBusy || reloadRequired"
          @select-channel="applyDirectChannel"
        />

        <div class="grid grid-cols-12 gap-4">
          <UiInput
v-model.trim="routeIdDraft"
            class="min-w-0 col-span-12 sm:col-span-6"
            label="路由标识 (route id)"
            density="comfortable"
            @blur="commitRouteId"
            @keyup.enter="commitRouteId"
          />
          <UiInput v-model.trim="selectedProvider.displayName" class="min-w-0 col-span-12 sm:col-span-6" label="显示名称" density="comfortable" placeholder="例如 Local Proxy" />
          <UiSelect
v-model="selectedProvider.api"
            class="min-w-0 col-span-12 sm:col-span-6"
            label="API 协议"
            :items="apiProtocols"
            item-title="title"
            item-value="value"
          />
          <UiInput v-model.trim="selectedProvider.baseURL" class="min-w-0 col-span-12 sm:col-span-6" label="Base URL" density="comfortable" placeholder="例如 http://127.0.0.1:9996" />
          <UiInput
v-model.trim="selectedProvider.apiKeyEnv"
            class="min-w-0 col-span-12"
            label="凭据引用名 (apiKeyEnv，可自动生成)"
            density="comfortable"
            placeholder="留空自动生成，例如 LOCAL_API_KEY"
          />
          <AgentCredentialInput
v-model="selectedProvider.apiKey"
            class="min-w-0 col-span-12" :present="selectedProvider.apiKeyPresent" :action="selectedProvider.apiKeyAction" :masked="selectedProvider.apiKeyMasked"
            autocomplete="new-password" placeholder="填写 API Key"
            clearable @update:model-value="onAPIKeyInput(selectedProvider)" @clear="clearAPIKey(selectedProvider)"
          />
        </div>

        <AgentProviderModels
          :target="selectedProviderKey"
          :can-import="Boolean(quickPickType)"
          :models="selectedProvider.models"
          :baseline="settings?.providers?.[selectedProviderKey]?.models"
          :model-id="model => model.id"
          empty-title="添加至少一个模型后，它才会出现在 DSH 的模型选择器中。"
          remove-spacing="mt-4"
          @add="addModel(selectedProvider)"
          @remove="(_, index) => selectedProvider && removeModel(selectedProvider, index)"
          @import="importProxyModelsToProvider"
        >
          <template #default="{ model }">
            <div class="grid grid-cols-12 gap-4">
              <UiInput v-model.trim="model.id" class="min-w-0 col-span-12 sm:col-span-6" label="模型 ID" density="comfortable" placeholder="例如 opus、deepseek" />
              <UiInput v-model.trim="model.name" class="min-w-0 col-span-12 sm:col-span-6" label="显示名称" density="comfortable" placeholder="例如 Claude Opus" />
            </div>

            <!-- 输入模态 -->
            <div class="flex items-center gap-4 mt-3 mb-3">
              <span class="text-sm font-medium font-bold">输入模态</span>
              <UiCheckbox :model-value="model.input?.includes('text') ?? false" label="文本" density="compact" hide-details @update:model-value="setModelInput(model, 'text', !!$event)" />
              <UiCheckbox :model-value="model.input?.includes('image') ?? false" label="图片" density="compact" hide-details @update:model-value="setModelInput(model, 'image', !!$event)" />
            </div>

            <!-- 推理等级 -->
            <div class="reasoning-section mt-4">
              <div class="flex items-center justify-between mb-2">
                <div>
                  <div class="text-sm font-medium font-bold">推理等级 (Reasoning Efforts)</div>
                </div>
                <UiSwitch :model-value="!!model.reasoningEfforts" :label="model.reasoningEfforts ? '支持' : '不支持'" @update:model-value="setModelReasoning(model, !!$event)" />
              </div>
              <Transition name="ui-expand">
                <div v-show="!!model.reasoningEfforts" class="reasoning-levels pl-1">
                  <div v-for="level in reasoningLevels" :key="level.value" class="reasoning-row flex items-center gap-2 mb-2">
                    <UiCheckbox :model-value="!!model.reasoningEfforts && level.value in model.reasoningEfforts" density="compact" hide-details class="grow-0" @update:model-value="setReasoningLevel(model, level.value, !!$event)" />
                    <UiBadge :color="level.color" size="small" label>{{ level.title }}</UiBadge>
                    <span class="text-xs text-muted-foreground">{{ level.description }}</span>
                  </div>
                </div>
              </Transition>
            </div>

            <!-- 上下文与输出限制（对应 DSH settings.yaml 的 contextWindow / maxTokens 字段） -->
            <div class="grid grid-cols-12 gap-4 mt-4">
              <UiInput
v-model.number="model.contextWindow"
                class="min-w-0 col-span-12 sm:col-span-6"
                label="最大上下文 (contextWindow)"
                density="comfortable"
                type="number"
                min="1"
                placeholder="例如 131072"
              />
              <UiInput
v-model.number="model.maxTokens"
                class="min-w-0 col-span-12 sm:col-span-6"
                label="最大输出长度 (maxTokens)"
                density="comfortable"
                type="number"
                min="1"
                placeholder="例如 8192"
              />
            </div>
          </template>
        </AgentProviderModels>
      </AgentProviderCard>
    </AgentProviderLayout>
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
import UiCard from '@/shared/ui/card/Card.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, ref, watch } from 'vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import type { DSHSettings, DSHProvider, DSHModel, SaveDSHSettings, ApiTab } from '@/types'
import { clientConfigApi } from '@/api/clients'
import ProxyProtocolPicker from '@/features/clients/components/ProxyProtocolPicker.vue'
import { useProxyProtocolPick } from '@/features/clients/composables/useProxyProtocolPick'
import { useProxyModelImport } from '@/features/clients/composables/useProxyModelImport'
import type { ConversationProtocol } from '@/features/channels'
import { formatDirectChannelBaseUrl, type DirectChannelSelection } from '@/features/clients/utils/directChannel'
import { buildDSHModel } from '@/features/clients/utils/proxyModelImport'
import { optionalModelLimit } from '@/features/clients/utils/modelLimit'
import { useToast } from '@/shared/composables/useToast'
import { useConfirm } from '@/shared/composables/useConfirm'

const { showToast } = useToast()
const { askConfirm, dialog: confirmDialog } = useConfirm()

// ---- 常量 ----

const apiProtocols = [
  { title: 'Anthropic Messages', value: 'anthropic-messages' },
  { title: 'OpenAI Completions', value: 'openai-completions' },
  { title: 'OpenAI Responses', value: 'openai-responses' },
  { title: 'Gemini Generate Content', value: 'gemini-generate-content' }
]

// 渠道协议 -> DSH 协议映射
const protocolForChannelType: Record<ApiTab, string> = {
  messages: 'anthropic-messages',
  responses: 'openai-responses',
  gemini: 'gemini-generate-content',
  chat: 'openai-completions',
  images: 'openai-completions',
  embeddings: 'openai-completions',
  decisions: 'openai-completions'
}

const reasoningLevels = [
  { value: 'off', title: 'Off', color: 'grey', description: '关闭思考' },
  { value: 'medium', title: 'Medium', color: 'info', description: '中等推理强度' },
  { value: 'high', title: 'High', color: 'success', description: '高推理强度' },
  { value: 'max', title: 'Max', color: 'warning', description: '最大推理强度' }
]

// ---- 状态 ----

const { importing, importModels } = useProxyModelImport(
  message => showToast(message, 'success'),
  (error, fallback) => showToast(error instanceof Error ? error.message : fallback, 'error')
)
const providers = ref<Record<string, DSHProvider>>({})
const providerKeys = ref<string[]>([])
const selectedProviderKey = ref('')
const providerList = computed(() => providerKeys.value.map(key => {
  const provider = providers.value[key]
  const api = provider?.api
  return {
    key, id: key, title: provider?.displayName || key,
    badge: api ? { color: protocolColor(api), text: protocolLabel(api) } : undefined
  }
}))
const defaultModelProvider = ref('')
const defaultModelModel = ref('')

// 路由标识编辑草稿
const routeIdDraft = ref('')

// ---- 计算属性 ----

const selectedProvider = computed(() => {
  if (!selectedProviderKey.value) return null
  return providers.value[selectedProviderKey.value] ?? null
})

const defaultModelOptions = computed(() => {
  if (!defaultModelProvider.value) return []
  const provider = providers.value[defaultModelProvider.value]
  if (!provider?.models) return []
  return provider.models.map(m => ({ id: m.id, label: m.name || m.id }))
})

// ---- 协议选择（连接本代理） ----

// DSH 的 apiKeyEnv 是凭据引用名。用户只填 API Key 时，为它生成一个稳定、
// 符合 DSH 引用格式的名称，避免把环境变量配置暴露成必填步骤。
const generatedAPIKeyReference = (routeId: string) => {
  let normalized = routeId.trim().toUpperCase().replace(/[^A-Z0-9_]/g, '_')
  if (!normalized) normalized = 'PROVIDER'
  if (/^[0-9]/.test(normalized)) normalized = `_${normalized}`
  return `${normalized}_API_KEY`
}

const ensureAPIKeyReference = (provider: DSHProvider, routeId = selectedProviderKey.value) => {
  if (!provider.apiKeyEnv?.trim()) {
    provider.apiKeyEnv = generatedAPIKeyReference(routeId)
  }
}

const applyProtocol = (type: ApiTab, baseUrl: string) => {
  const provider = selectedProvider.value
  if (!provider || editorBusy.value || reloadRequired.value) return
  provider.api = protocolForChannelType[type]
  provider.baseURL = baseUrl
  ensureAPIKeyReference(provider)
}

const dshApiToProtocol: Record<string, ConversationProtocol> = {
  'anthropic-messages': 'messages',
  'openai-responses': 'responses',
  'gemini-generate-content': 'gemini',
  'openai-completions': 'chat'
}

const currentConversationProtocol = computed<ConversationProtocol | null>(() =>
  selectedProvider.value?.api ? (dshApiToProtocol[selectedProvider.value.api] ?? null) : null
)

const applyDirectChannel = ({ protocol, channel, baseUrl, apiKey }: DirectChannelSelection) => {
  const provider = selectedProvider.value
  if (!provider || editorBusy.value || reloadRequired.value) return
  provider.api = protocolForChannelType[protocol]
  provider.baseURL = formatDirectChannelBaseUrl(baseUrl, 'dsh', protocol, channel.useFullUrl)
  provider.apiKey = apiKey
  onAPIKeyInput(provider)
  showToast(`已填入渠道「${channel.name}」的地址与密钥，保存后生效`, 'success')
}

const { selectedType: quickPickType, loading: protocolLoading } = useProxyProtocolPick(selectedProviderKey, applyProtocol)

// ---- 侦听器 ----

// 切换提供商只更新路由标识，模型草稿始终归各自提供商持有。
watch(selectedProviderKey, () => {
  routeIdDraft.value = selectedProviderKey.value
})

// ---- 方法 ----

// 一键导入本代理模型（按所选协议分组，导入即替换）
const importProxyModelsToProvider = () => {
  if (editorBusy.value || reloadRequired.value) return
  const provider = selectedProvider.value
  const type = quickPickType.value
  if (!provider || !type) return
  return importModels(type, buildDSHModel, models => { provider.models = models })
}

// 直接编辑所属模型的草稿，避免同名模型跨提供商共享临时状态。
const setModelInput = (model: DSHModel, type: string, enabled: boolean) => {
  const values = new Set(model.input ?? [])
  if (enabled) values.add(type)
  else values.delete(type)
  model.input = [...values]
}
const setModelReasoning = (model: DSHModel, enabled: boolean) => {
  model.reasoningEfforts = enabled
    ? Object.fromEntries(reasoningLevels.map(level => [level.value, level.value === 'off' ? null : level.value]))
    : false
}
const setReasoningLevel = (model: DSHModel, level: string, enabled: boolean) => {
  const efforts = model.reasoningEfforts || {}
  if (enabled) efforts[level] = level === 'off' ? null : level
  else delete efforts[level]
  model.reasoningEfforts = efforts
}
// 从后端响应里安全取出 provider 集合与有序 key 列表。
// 后端在某些异常路径下（如历史构建的 nil slice）会返回 null，
// 直接 [...null] 会抛 "undefined is not iterable"，这里统一归一为 []。
const normalizeDSHSettings = (loaded: Partial<DSHSettings>) => {
  const providerMap = loaded.providers ?? {}
  const providerKeys = Array.isArray(loaded.providerKeys)
    ? loaded.providerKeys.filter(k => typeof k === 'string' && k in providerMap)
    : []
  const credentials = loaded.credentials ?? {}
  return { providerMap, providerKeys, credentials }
}

const editor = useClientConfig({
  read: clientConfigApi.getDSHSettings,
  draft: () => [providers.value, providerKeys.value, defaultModelProvider.value, defaultModelModel.value],
  otherBusy: () => importing.value || protocolLoading.value,
  loadError: '加载 DSH 配置失败',
  // 写入已过提交点时重新读取两份文件的实际状态。
  reloadOnCommitted: true,
  apply(loaded) {
    const { providerMap, providerKeys: orderedKeys, credentials } = normalizeDSHSettings(loaded)
    providers.value = Object.fromEntries(Object.entries(providerMap).map(([key, provider]) => {
      const credential = credentials[key]
      return [key, {
        ...provider,
        models: provider.models ? structuredClone(provider.models) : [],
        apiKey: '',
        apiKeyMasked: credential?.apiKeyMasked ?? '',
        apiKeyPresent: credential?.apiKeyPresent ?? false,
        apiKeyAction: 'keep'
      }]
    }))
    // 后端给的顺序缺失时从 map key 补齐，保持"文件顺序优先、字母序兜底"的约定。
    providerKeys.value = orderedKeys.length
      ? orderedKeys
      : Object.keys(providerMap).sort()
    defaultModelProvider.value = loaded.defaultModel?.provider ?? ''
    defaultModelModel.value = loaded.defaultModel?.model ?? ''
    if (!providerKeys.value.includes(selectedProviderKey.value)) selectedProviderKey.value = providerKeys.value[0] ?? ''
    routeIdDraft.value = selectedProviderKey.value
  }
})
const { settings, busy: editorBusy, reloadRequired, save } = editor

const addProvider = () => {
  let index = providerKeys.value.length + 1
  let key = `provider-${index}`
  while (key in providers.value) {
    index += 1
    key = `provider-${index}`
  }
  providers.value[key] = {
    api: 'anthropic-messages',
    baseURL: '',
    apiKeyEnv: '',
    apiKey: '',
    apiKeyMasked: '',
    apiKeyPresent: false,
    apiKeyAction: 'keep',
    models: []
  }
  providerKeys.value.push(key)
  selectedProviderKey.value = key
}

const removeProvider = (key: string) => {
  if (!key) return
  const provider = providers.value[key]
  const name = provider?.displayName || key
  askConfirm({
    message: `删除提供商“${name}”及其所有模型？`,
    confirmText: '删除',
    action: () => {
      delete providers.value[key]
      providerKeys.value = providerKeys.value.filter(k => k !== key)
      if (defaultModelProvider.value === key) {
        defaultModelProvider.value = ''
        defaultModelModel.value = ''
      }
      selectedProviderKey.value = providerKeys.value[0] ?? ''
    }
  })
}

const addModel = (provider: DSHProvider) => {
  if (!provider.models) provider.models = []
  provider.models.push({ id: '', name: '', input: ['text'] })
}

const commitRouteId = () => {
  const newKey = routeIdDraft.value.trim()
  if (!newKey || newKey === selectedProviderKey.value) {
    routeIdDraft.value = selectedProviderKey.value
    return
  }
  if (newKey in providers.value) {
    showToast(`路由标识 "${newKey}" 已存在`, 'error')
    routeIdDraft.value = selectedProviderKey.value
    return
  }
  const oldKey = selectedProviderKey.value
  const provider = providers.value[oldKey]
  delete providers.value[oldKey]
  providers.value[newKey] = provider
  const idx = providerKeys.value.indexOf(oldKey)
  if (idx >= 0) providerKeys.value[idx] = newKey
  selectedProviderKey.value = newKey
  if (defaultModelProvider.value === oldKey) {
    defaultModelProvider.value = newKey
  }
}

const removeModel = (provider: DSHProvider, idx: number) => {
  if (!provider.models) return
  provider.models.splice(idx, 1)
}

// API Key 是写入型字段：GET 只带脱敏状态，输入框本身始终保持空白。
const onAPIKeyInput = (provider: DSHProvider) => {
  if (provider.apiKey?.trim()) {
    ensureAPIKeyReference(provider)
    provider.apiKeyAction = 'replace'
  } else if (provider.apiKeyAction !== 'remove') {
    provider.apiKeyAction = 'keep'
  }
}

const clearAPIKey = (provider: DSHProvider) => {
  provider.apiKey = ''
  provider.apiKeyMasked = ''
  provider.apiKeyPresent = false
  provider.apiKeyAction = 'remove'
}

// 从 UI 状态收集模型配置
const collectModelConfig = (model: DSHModel): DSHModel => ({
  ...model,
  name: model.name || undefined,
  contextWindow: optionalModelLimit(model.contextWindow, '模型 ' + model.id + ' 的上下文窗口'),
  maxTokens: optionalModelLimit(model.maxTokens, '模型 ' + model.id + ' 的最大输出')
})
const saveSettings = () => save(async current => {
  commitRouteId()
  // 收集所有 provider 的模型配置。按 providerKeys 顺序构建，保证写出的
  // settings.yaml 中 provider 排列与列表一致（后端也按此顺序落盘）。
  const providersPayload: Record<string, DSHProvider> = {}
  const orderedKeys: string[] = []
  for (const key of providerKeys.value) {
    if (typeof key !== 'string' || !key || key in providersPayload) continue
    const provider = providers.value[key]
    if (!provider) continue
    if (provider.apiKeyAction === 'replace' && provider.apiKey?.trim()) {
      ensureAPIKeyReference(provider, key)
    }
    providersPayload[key] = {
      apiKeyEnv: provider.apiKeyEnv || undefined,
      api: provider.api || undefined,
      baseURL: provider.baseURL || undefined,
      displayName: provider.displayName || undefined,
      models: (provider.models ?? []).map(m => collectModelConfig(m))
    }
    orderedKeys.push(key)
  }

  const credentialUpdates: NonNullable<SaveDSHSettings['credentialUpdates']> = {}
  for (const key of orderedKeys) {
    const provider = providers.value[key]
    if (!provider || !provider.apiKeyAction || provider.apiKeyAction === 'keep') continue
    credentialUpdates[key] = {
      action: provider.apiKeyAction,
      apiKey: provider.apiKeyAction === 'replace' ? provider.apiKey : undefined
    }
  }

  const defaultModel = (defaultModelProvider.value && defaultModelModel.value)
    ? { provider: defaultModelProvider.value, model: defaultModelModel.value }
    : null
  const hasCredentialUpdates = Object.keys(credentialUpdates).length > 0

  const response = await clientConfigApi.saveDSHSettings({
    revision: current.revision,
    providers: providersPayload,
    providerKeys: orderedKeys,
    defaultModel,
    credentialUpdates: hasCredentialUpdates ? credentialUpdates : undefined
  })
  return hasCredentialUpdates
    ? `DSH 配置已保存，凭据已更新到 ${response.credentialsPath}`
    : `DSH 配置已保存到 ${response.path}`
})

const protocolLabel = (protocol: string) => apiProtocols.find(p => p.value === protocol)?.title ?? protocol
const protocolColor = (protocol: string) => {
  const colors: Record<string, string> = {
    'anthropic-messages': 'success',
    'openai-completions': 'info',
    'openai-responses': 'primary',
    'gemini-generate-content': 'deep-purple'
  }
  return colors[protocol] ?? 'default'
}
</script>

<style scoped>
@reference "@/styles/index.css";

.reasoning-section { @apply [border:1px_solid_color-mix(in_srgb,_var(--foreground)_12%,_transparent)] rounded-control [padding:12px_16px]; }
.reasoning-row { @apply flex-nowrap; }
</style>
