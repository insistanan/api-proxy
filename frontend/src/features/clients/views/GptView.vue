<template>
  <AgentConfigPage title="GPT 配置" tool="codex" prompt-agent="codex" class="gpt-page" :editor="editor" refresh-variant="outlined" @save="saveSettings">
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
      class="mb-5"
    />

    <UiCard :inert="editorBusy || reloadRequired" class="settings-card agent-config-panel">
      <div class="agent-config-panel-header">
        <div>
          <div class="agent-config-panel-title">代理连接</div>
        </div>
      </div>
      <hr class="border-0 border-t border-border" />
      <div class="p-4 p-5">
        <section class="agent-config-callout mb-4 channel-quick-pick">
          <div class="agent-config-callout__title">
            <UiIcon size="18">mdi-lightning-bolt</UiIcon>
            连接本代理
          </div>
          <div>
            <UiButton color="primary" variant="tonal" prepend-icon="mdi-link-variant" :loading="connecting" @click="connectToProxy">
              一键连接本代理（{{ defaultBaseUrl || 'http://localhost:.../v1' }}）
            </UiButton>
          </div>
        </section>

        <hr class="border-0 border-t border-border my-4" />

        <UiSelect
v-model="provider" searchable
          creatable
          :items="providerOptions"
          item-title="title"
          item-value="value"
          :return-object="false"
          label="Model Provider"
          placeholder="选择已有 provider，或输入 provider 名称"
        >
          <template #item="{ item }">
            <span class="min-w-0"><span class="block">{{ item.title }}</span><span v-if="item.subtitle" class="block text-xs text-muted-foreground">{{ item.subtitle }}</span></span>
          </template>
        </UiSelect>

        <UiAlert v-if="settings?.activeProvider" type="info" class="mt-3 mb-4">
          当前 model_provider：<strong>{{ settings.activeProvider }}</strong>
        </UiAlert>

        <UiInput
          v-model.trim="baseUrl"
          label="Base URL"
          density="comfortable"
          placeholder="例如 http://localhost:9996/v1"
        />

        <AgentCredentialInput
          v-model="apiKey" :present="apiKeyPresent" :masked="apiKeyMasked"
          label="OPENAI_API_KEY" class="mt-4" placeholder="输入 API Key" clear-label="清除已保存 API Key"
          clearable @update:model-value="updateAPIKey()" @clear="clearAPIKey"
        />
      </div>
    </UiCard>

    <CodexModelCatalog :settings="settings" class="mb-5" @saved="loadSettings" />
  </AgentConfigPage>
</template>

<script setup lang="ts">
import AgentCredentialInput from '@/features/clients/components/AgentCredentialInput.vue'
import AgentConfigPage from '@/features/clients/components/AgentConfigPage.vue'
import { useClientConfig } from '@/features/clients/composables/useClientConfig'
import { useCredentialDraft } from '@/features/clients/composables/useCredentialDraft'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
// Codex CLI 配置页：
// - 代理连接：只修改所选 [model_providers.<provider>] 的 base_url，不切换根级 model_provider；
//   Base URL 留空保存会删除该字段；一键连接会填充本代理 Responses 地址（Codex 固定走 Responses 协议）
//   与当前代理访问密钥。
// - 模型目录：见 CodexModelCatalog.vue。
import { computed, ref, watch } from 'vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import CodexModelCatalog from '@/features/clients/components/CodexModelCatalog.vue'
import { useProxyConnection } from '@/features/clients/composables/useProxyProtocolPick'
import { clientConfigApi } from '@/api/clients'

const provider = ref('')
const baseUrl = ref('')
const {
  value: apiKey, masked: apiKeyMasked, present: apiKeyPresent, action: apiKeyAction,
  load: loadAPIKey, update: updateAPIKey, clear: clearAPIKey
} = useCredentialDraft(true)

const { connecting, defaultBaseUrl, preview, connect } = useProxyConnection((url, key) => {
  baseUrl.value = url
  if (key) updateAPIKey(key)
}, true)

const editor = useClientConfig({
  read: clientConfigApi.getCodexSettings,
  draft: () => [provider.value, baseUrl.value, apiKey.value, apiKeyAction.value],
  otherBusy: () => connecting.value,
  loadError: '加载 GPT 配置失败',
  apply(loaded) {
    provider.value = loaded.selectedProvider
    baseUrl.value = loaded.providers.find(item => item.id === loaded.selectedProvider)?.baseUrl ?? ''
    loadAPIKey(loaded.apiKeyPresent, loaded.apiKeyMasked)
    preview()
  }
})
const { settings, busy: editorBusy, reloadRequired, load: loadSettings, save } = editor

const providerOptions = computed(() => (settings.value?.providers ?? []).map(item => ({
  title: item.name ? `${item.id}（${item.name}）` : item.id,
  value: item.id,
  subtitle: item.baseUrl || '未配置 Base URL'
})))

const selectedProvider = computed(() => settings.value?.providers.find(item => item.id === provider.value))

watch(selectedProvider, selected => {
  baseUrl.value = selected?.baseUrl ?? ''
}, { flush: 'sync' })

const connectToProxy = () => {
  if (!editorBusy.value && !reloadRequired.value) return connect()
}

const saveSettings = () => save(async current => {
  const providerID = provider.value.trim()
  if (!providerID) throw new Error('请选择或输入 Model Provider')
  const response = await clientConfigApi.saveCodexSettings({
    revision: current.revision,
    provider: providerID,
    baseUrl: baseUrl.value,
    apiKeyAction: apiKeyAction.value,
    apiKey: apiKey.value
  })
  return `已保存到 ${response.configPath}`
})
</script>
