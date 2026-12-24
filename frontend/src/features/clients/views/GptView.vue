<template>
  <AgentConfigPage
    title="GPT 配置"
    tool="codex"
    prompt-agent="codex"
    class="gpt-page"
    :editor="editor"
    refresh-variant="outlined"
    @save="saveSettings"
  >
    <details
      v-if="settings"
      class="mb-4"
      :open="!settings.configExists || !settings.authExists || !settings.modelsExists"
    >
      <summary class="py-2 text-sm font-medium">Codex 文件位置 · 配置、凭据、模型目录</summary>
      <AgentConfigLocation
        :label="settings?.configExists ? 'Codex 配置文件' : '首次保存将创建 Codex 配置文件'"
        :path="settings?.configPath"
      />
      <AgentConfigLocation
        :label="settings?.authExists ? 'Codex 凭据文件' : '设置 API Key 后将创建凭据文件'"
        :path="settings?.authPath"
      />
      <AgentConfigLocation
        :label="settings?.modelsExists ? 'Codex 模型目录' : '保存模型后将创建模型目录文件'"
        :path="settings?.modelsPath"
      />
    </details>

    <UiCard :inert="editorBusy || reloadRequired" class="settings-card agent-config-panel mb-5">
      <div class="agent-config-panel-header">
        <div>
          <div class="agent-config-panel-title">代理连接</div>
        </div>
      </div>
      <hr class="border-0 border-t border-border" />
      <div class="agent-connection p-4">
        <ConnectionQuickFill
          protocol="responses"
          :default-base-url="defaultBaseUrl"
          :connecting="connecting"
          :disabled="editorBusy || reloadRequired"
          @connect-proxy="connectToProxy"
          @select-channel="applyDirectChannel"
        />

        <hr class="border-0 border-t border-border my-4" />

        <UiSelect
          v-model="provider"
          searchable
          creatable
          :items="providerOptions"
          item-title="title"
          item-value="value"
          :return-object="false"
          label="Model Provider"
          placeholder="选择已有 provider，或输入自定义名称（如 local）"
        >
          <template #item="{ item }">
            <span class="min-w-0"
              ><span class="block">{{ item.title }}</span
              ><span v-if="item.subtitle" class="block text-xs text-muted-foreground">{{ item.subtitle }}</span></span
            >
          </template>
        </UiSelect>

        <UiAlert v-if="settings?.activeProvider" type="info" class="mt-3 mb-4">
          当前生效提供商（model_provider）：<strong>{{ settings.activeProvider }}</strong>
        </UiAlert>
        <UiAlert v-else type="warning" class="mt-3 mb-4">
          尚未设置生效提供商（model_provider），Codex 默认连接官方 OpenAI。开启下方开关并保存即可生效。
        </UiAlert>

        <UiInput
          v-model.trim="baseUrl"
          label="Base URL"
          density="comfortable"
          placeholder="例如 http://localhost:8996/v1"
          hint="清空地址后保存将移除该提供商的 base_url 字段。"
          persistent-hint
        />

        <AgentCredentialInput
          v-model="apiKey"
          :present="apiKeyPresent"
          :action="apiKeyAction"
          :masked="apiKeyMasked"
          label="OPENAI_API_KEY"
          class="mt-4"
          placeholder="输入 API Key"
          clear-label="清除已保存 API Key"
          clearable
          @update:model-value="updateAPIKey()"
          @clear="clearAPIKey"
        />

        <div class="mt-4 border-t border-border pt-4">
          <UiSwitch
            v-model="setActive"
            label="设为当前生效提供商"
            :hint="activeProviderHint"
            :disabled="isCurrentActiveProvider"
          />
        </div>
      </div>
    </UiCard>

    <UiCard :inert="editorBusy || reloadRequired" class="settings-card agent-config-panel mb-5">
      <div class="agent-config-panel-header">
        <div>
          <div class="agent-config-panel-title">运行与隐私</div>
          <p class="agent-config-panel-subtitle">
            控制 Codex 后台守护进程、Statsig、遥测上报与更新检查，随上方保存写入 config.toml。
          </p>
        </div>
        <UiButton
          variant="tonal"
          color="primary"
          size="small"
          prepend-icon="mdi-shield-off-outline"
          :disabled="editorBusy || reloadRequired || allRuntimeDisabled"
          @click="disableAllRuntime"
        >
          关闭守护进程与全部遥测
        </UiButton>
      </div>
      <hr class="border-0 border-t border-border" />
      <div class="grid grid-cols-1 gap-4 p-4 sm:grid-cols-2">
        <UiSwitch
          v-model="runtime.daemonAutoStart"
          label="后台守护进程（daemon_auto_start）"
          hint="关闭后默认直接运行，不自动拉起后台 app-server 守护进程。"
        />
        <UiSwitch
          v-model="runtime.statsigGates"
          label="Statsig 特性开关（statsig_gates）"
          hint="关闭后不再向 Statsig 拉取远程特性开关。"
        />
        <UiSwitch
          v-model="runtime.analyticsEnabled"
          label="使用分析（analytics.enabled）"
          hint="关闭匿名使用统计上报。"
        />
        <UiSwitch
          v-model="runtime.feedbackEnabled"
          label="反馈上报（feedback.enabled）"
          hint="关闭内置反馈数据上报。"
        />
        <UiSwitch
          v-model="runtime.otelEnabled"
          label="OpenTelemetry 遥测（otel）"
          hint="关闭后将 exporter / trace_exporter / metrics_exporter 设为 none 并关闭提示词记录。"
        />
        <UiSwitch
          v-model="runtime.updateCheckEnabled"
          label="启动与内置更新检查"
          hint="同步控制 check_for_update_on_startup 与 features.in_app_updates。"
        />
      </div>
    </UiCard>

    <CodexModelCatalog
      :blocked="editorBusy || reloadRequired"
      :settings="settings"
      class="mb-5"
      @busy="catalogBusy = $event"
      @saved="refreshSettings"
    />
  </AgentConfigPage>
</template>

<script setup lang="ts">
import AgentCredentialInput from '@/features/clients/components/AgentCredentialInput.vue'
import AgentConfigPage from '@/features/clients/components/AgentConfigPage.vue'
import ConnectionQuickFill from '@/features/clients/components/ConnectionQuickFill.vue'
import { useClientConfig } from '@/features/clients/composables/useClientConfig'
import { useCredentialDraft } from '@/features/clients/composables/useCredentialDraft'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
// Codex CLI 配置页：
// - 代理连接：维护所选 [model_providers.<provider>]（新建时补齐 name / wire_api / requires_openai_auth）
//   与 auth.json 的 OPENAI_API_KEY，并按开关决定是否同步根级 model_provider；
//   Base URL 留空保存会删除该字段；一键连接会填充本代理 Responses 地址（Codex 固定走 Responses 协议）。
// - 运行与隐私：维护 config.toml 中的后台守护进程、Statsig、遥测与更新检查开关。
// - 模型目录：见 CodexModelCatalog.vue。
import { computed, reactive, ref, watch } from 'vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import CodexModelCatalog from '@/features/clients/components/CodexModelCatalog.vue'
import { useDirectChannelFill, useProxyConnection } from '@/features/clients/composables/useProxyProtocolPick'
import { DEFAULT_CODEX_RUNTIME_SETTINGS, DISABLED_CODEX_RUNTIME_SETTINGS } from '@/features/clients/utils/codexCatalog'
import { clientConfigApi } from '@/api/clients'

const DEFAULT_PROVIDER = 'local'
const catalogBusy = ref(false)
// 连接草稿只使用回填时的修订号，目录刷新不能替它接受外部文件修改。
let connectionRevision: string
const provider = ref('')
const baseUrl = ref('')
const setActive = ref(false)
const runtime = reactive({ ...DEFAULT_CODEX_RUNTIME_SETTINGS })
const {
  value: apiKey,
  masked: apiKeyMasked,
  present: apiKeyPresent,
  action: apiKeyAction,
  load: loadAPIKey,
  update: updateAPIKey,
  clear: clearAPIKey
} = useCredentialDraft(true)

const { connecting, defaultBaseUrl, preview, connect } = useProxyConnection(url => {
  if (!(provider.value ?? '').trim()) provider.value = DEFAULT_PROVIDER
  baseUrl.value = url
}, true)

const editor = useClientConfig({
  read: clientConfigApi.getCodexSettings,
  draft: () => [
    provider.value,
    baseUrl.value,
    setActive.value,
    apiKey.value,
    apiKeyAction.value,
    runtime.daemonAutoStart,
    runtime.statsigGates,
    runtime.analyticsEnabled,
    runtime.feedbackEnabled,
    runtime.otelEnabled,
    runtime.updateCheckEnabled
  ],
  otherBusy: () => connecting.value || catalogBusy.value,
  loadError: '加载 GPT 配置失败',
  apply(loaded) {
    connectionRevision = loaded.revision
    const nextProvider = loaded.selectedProvider || (loaded.providers.length === 0 ? DEFAULT_PROVIDER : '')
    provider.value = nextProvider
    baseUrl.value = loaded.providers.find(item => item.id === nextProvider)?.baseUrl ?? ''
    setActive.value = !loaded.activeProvider || (nextProvider !== '' && nextProvider === loaded.activeProvider)
    Object.assign(runtime, DEFAULT_CODEX_RUNTIME_SETTINGS, loaded.runtime)
    loadAPIKey(loaded.apiKeyPresent, loaded.apiKeyMasked)
    preview()
  }
})
const { settings, busy: editorBusy, reloadRequired, refresh: refreshSettings, save } = editor

const allRuntimeDisabled = computed(
  () =>
    !runtime.daemonAutoStart &&
    !runtime.statsigGates &&
    !runtime.analyticsEnabled &&
    !runtime.feedbackEnabled &&
    !runtime.otelEnabled &&
    !runtime.updateCheckEnabled
)

const runtimeChanged = computed(() => {
  const saved = settings.value?.runtime ?? DEFAULT_CODEX_RUNTIME_SETTINGS
  return (
    runtime.daemonAutoStart !== saved.daemonAutoStart ||
    runtime.statsigGates !== saved.statsigGates ||
    runtime.analyticsEnabled !== saved.analyticsEnabled ||
    runtime.feedbackEnabled !== saved.feedbackEnabled ||
    runtime.otelEnabled !== saved.otelEnabled ||
    runtime.updateCheckEnabled !== saved.updateCheckEnabled
  )
})

const disableAllRuntime = () => {
  Object.assign(runtime, DISABLED_CODEX_RUNTIME_SETTINGS)
}

const providerOptions = computed(() =>
  (settings.value?.providers ?? []).map(item => ({
    title: item.name ? `${item.id}（${item.name}）` : item.id,
    value: item.id,
    subtitle: item.baseUrl || '未配置 Base URL'
  }))
)

const isCurrentActiveProvider = computed(
  () => Boolean(settings.value?.activeProvider) && (provider.value ?? '').trim() === settings.value?.activeProvider
)

const activeProviderHint = computed(() => {
  if (isCurrentActiveProvider.value) return '当前提供商已是生效的 model_provider'
  if (settings.value?.activeProvider) {
    return `开启后保存将把 model_provider 从 ${settings.value.activeProvider} 切换为当前提供商；关闭则仅更新连接地址`
  }
  return '保存时将 model_provider 设为所选提供商，使 Codex 接入当前配置'
})

// 切换到已存在的 provider 时回填其 Base URL 和生效状态；输入新建 provider 名称时保留已修改的地址。
watch(
  provider,
  (id, previousId) => {
    const providers = settings.value?.providers ?? []
    const active = settings.value?.activeProvider ?? ''
    const nextID = (id ?? '').trim()
    const existing = providers.find(item => item.id === id)
    if (existing) {
      baseUrl.value = existing.baseUrl
      setActive.value = !active || existing.id === active
      return
    }
    const previousExisting = providers.find(item => item.id === previousId)
    if (previousExisting && baseUrl.value === previousExisting.baseUrl) {
      baseUrl.value = ''
    }
    if (active) {
      if (nextID === active) setActive.value = true
      else if (previousExisting) setActive.value = false
    }
  },
  { flush: 'sync' }
)

const connectToProxy = () => {
  if (!editorBusy.value && !reloadRequired.value) return connect()
}

const applyDirectChannel = useDirectChannelFill(
  'codex',
  () => editorBusy.value || reloadRequired.value,
  ({ baseUrl: rawUrl, apiKey: key }) => {
    if (!(provider.value ?? '').trim()) provider.value = DEFAULT_PROVIDER
    baseUrl.value = rawUrl
    updateAPIKey(key)
  }
)

const saveSettings = () =>
  save(async () => {
    const providerID = (provider.value ?? '').trim()
    if (!providerID && !runtimeChanged.value) throw new Error('请选择或输入 Model Provider')
    const response = await clientConfigApi.saveCodexSettings({
      revision: connectionRevision,
      provider: providerID,
      baseUrl: baseUrl.value,
      apiKeyAction: apiKeyAction.value,
      apiKey: apiKey.value,
      setActive: setActive.value,
      runtime: { ...runtime }
    })
    return `GPT 配置已保存到 ${response.configPath}`
  })
</script>
