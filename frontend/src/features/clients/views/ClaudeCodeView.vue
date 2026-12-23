<template>
  <AgentConfigPage
    title="Claude Code 配置"
    tool="claude"
    prompt-agent="claude-code"
    class="claude-code-page"
    :editor="editor"
    refresh-variant="outlined"
    @save="saveSettings"
  >
    <AgentConfigLocation :label="settings?.exists ? '当前配置文件' : '首次保存将创建配置文件'" :path="settings?.path">
      <UiBadge v-if="settings?.jsonc" size="x-small" label>JSONC 将在保存后规范化为 JSON</UiBadge>
    </AgentConfigLocation>

    <div class="grid grid-cols-12 gap-4">
      <div class="min-w-0 col-span-12">
        <UiCard :inert="editorBusy || reloadRequired" class="settings-card agent-config-panel h-full">
          <div class="agent-config-panel-header">
            <div class="agent-config-panel-title">代理连接</div>
          </div>
          <hr class="border-0 border-t border-border" />
          <div class="agent-connection p-4">
            <!-- 连接本代理或直连 messages 协议渠道 -->
            <ConnectionQuickFill
              protocol="messages"
              :default-base-url="defaultBaseUrl"
              :connecting="connecting"
              :disabled="editorBusy || reloadRequired"
              @connect-proxy="connectToProxy"
              @select-channel="applyDirectChannel"
            />

            <hr class="border-0 border-t border-border my-4" />
            <UiInput
              v-model.trim="baseUrl"
              label="Anthropic Base URL"
              density="comfortable"
              placeholder="例如 http://127.0.0.1:8080"
            />
            <UiRadioGroup v-model="credentialKind" aria-label="认证方式" inline class="mt-2 mb-1">
              <UiRadio label="认证令牌" value="authToken" />
              <UiRadio label="API Key" value="apiKey" />
            </UiRadioGroup>
            <p
              v-if="settings && settings.credentialKind !== credentialKind"
              class="my-2 text-sm text-warning"
              role="status"
            >
              切换认证方式将影响 ANTHROPIC_AUTH_TOKEN 和 ANTHROPIC_API_KEY，请核对下方凭据后保存。
            </p>
            <AgentCredentialInput
              v-model="credential"
              :present="credentialPresent"
              :action="credentialAction"
              :masked="credentialMasked"
              :label="credentialKind === 'authToken' ? 'ANTHROPIC_AUTH_TOKEN' : 'ANTHROPIC_API_KEY'"
              placeholder="输入密钥"
              clearable
              @update:model-value="updateCredential()"
              @clear="clearCredential"
            />
            <div class="mt-4 border-t border-border pt-4">
              <UiSwitch
                v-model="skipLogin"
                label="跳过登录"
                hint="写入 .claude.json 的 hasCompletedOnboarding，跳过官方登录与首次初始化引导；关闭后恢复登录流程"
              />
            </div>
          </div>
        </UiCard>
      </div>
    </div>

    <UiCard :inert="editorBusy || reloadRequired" class="settings-card agent-config-panel mt-5">
      <div class="agent-config-panel-header">
        <div>
          <h2 class="agent-config-panel-title">Fast 模式</h2>
          <div class="agent-config-panel-subtitle">
            控制全局默认是否开启 Fast 模式；关闭时仍可在会话内用 /fast 临时开启。
          </div>
        </div>
      </div>
      <hr class="border-0 border-t border-border" />
      <div class="p-4 flex flex-wrap items-center gap-x-6 gap-y-2">
        <UiSwitch v-model="fastMode" label="开启 Fast 模式" hint="开启后所有新会话默认启用 Fast 模式" />
        <UiSwitch
          v-model="skipFastModeOrgCheck"
          label="跳过代理组织检查"
          hint="经代理使用令牌认证时建议开启，避免因组织校验拒绝 Fast 模式"
        />
      </div>
    </UiCard>

    <UiCard :inert="editorBusy || reloadRequired" class="settings-card agent-config-panel mt-5">
      <div class="agent-config-panel-header">
        <div>
          <h2 class="agent-config-panel-title">模型族与上下文</h2>
          <div class="agent-config-panel-subtitle">
            为空时不会写入对应环境变量，Claude Code 将使用自身默认模型。每个模型族可独立勾选 1M 上下文。
          </div>
        </div>
        <div class="agent-config-panel-actions">
          <UiButton
            size="small"
            color="secondary"
            variant="tonal"
            prepend-icon="mdi-download"
            :loading="importing"
            @click="importModelDefaultsFromProxy"
            >导入本代理模型</UiButton
          >
        </div>
      </div>
      <hr class="border-0 border-t border-border" />
      <div class="p-4">
        <div
          v-for="item in modelDefaults"
          :key="item.family"
          class="grid grid-cols-12 gap-3 py-3 model-default-row"
          role="group"
          :aria-label="familyTitle(item.family)"
        >
          <div class="min-w-0 col-span-12 md:col-span-3 flex items-center sm:pt-5">
            <UiBadge :color="familyColor(item.family)" label>{{ familyTitle(item.family) }}</UiBadge>
          </div>
          <UiInput
            v-model.trim="item.model"
            class="min-w-0 col-span-12 md:col-span-4"
            label="模型标识"
            density="comfortable"
            :placeholder="`${familyTitle(item.family)} 默认模型`"
          />
          <UiInput
            v-model.trim="item.name"
            class="min-w-0 col-span-12 md:col-span-3"
            label="显示名称"
            density="comfortable"
            placeholder="可选"
          />
          <div class="min-w-0 col-span-12 md:col-span-2 flex items-center sm:pt-5">
            <UiTooltip text="启用 1M 上下文（写入模型标识追加 [1m] 后缀）">
              <template #activator>
                <UiCheckbox v-model="item.supports1M" label="1M" density="compact" hide-details color="primary" />
              </template>
            </UiTooltip>
          </div>
        </div>
      </div>
    </UiCard>
  </AgentConfigPage>
</template>

<script setup lang="ts">
import { runWithBusy } from '@/shared/composables/runWithBusy'

import AgentCredentialInput from '@/features/clients/components/AgentCredentialInput.vue'
import AgentConfigPage from '@/features/clients/components/AgentConfigPage.vue'
import ConnectionQuickFill from '@/features/clients/components/ConnectionQuickFill.vue'
import { useClientConfig } from '@/features/clients/composables/useClientConfig'
import { useCredentialDraft } from '@/features/clients/composables/useCredentialDraft'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiRadio from '@/shared/ui/check/Radio.vue'
import UiRadioGroup from '@/shared/ui/check/RadioGroup.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import { ref } from 'vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import type { ClaudeCodeModelDefault } from '@/types'
import { clientConfigApi } from '@/api/clients'
import { buildClaudeCodeModelDefaults } from '@/features/clients/utils/proxyModelImport'
import { useDirectChannelFill, useProxyConnection } from '@/features/clients/composables/useProxyProtocolPick'
import { fetchProxyModelIds } from '@/features/clients/services/client-config'
import { useToast } from '@/shared/composables/useToast'

const { showToast } = useToast()

const baseUrl = ref('')
const credentialKind = ref<'authToken' | 'apiKey'>('authToken')
const {
  value: credential,
  masked: credentialMasked,
  present: credentialPresent,
  action: credentialAction,
  load: loadCredential,
  update: updateCredential,
  clear: clearCredential
} = useCredentialDraft()
const fastMode = ref(false)
const skipFastModeOrgCheck = ref(false)
const skipLogin = ref(false)
const modelDefaults = ref<ClaudeCodeModelDefault[]>([])

const importing = ref(false)
const { connecting, defaultBaseUrl, preview, connect } = useProxyConnection(url => {
  baseUrl.value = url
})

const familyTitles: Record<string, string> = { fable: 'Fable', opus: 'Opus', sonnet: 'Sonnet', haiku: 'Haiku' }
const familyColors: Record<string, string> = { fable: 'primary', opus: 'warning', sonnet: 'success', haiku: 'info' }
const familyTitle = (family: string) => familyTitles[family] ?? family
const familyColor = (family: string) => familyColors[family] ?? 'default'

const editor = useClientConfig({
  read: clientConfigApi.getClaudeCodeSettings,
  draft: () => [
    baseUrl.value,
    credentialKind.value,
    credential.value,
    credentialAction.value,
    fastMode.value,
    skipFastModeOrgCheck.value,
    skipLogin.value,
    modelDefaults.value
  ],
  otherBusy: () => connecting.value || importing.value,
  loadError: '加载 Claude Code 配置失败',
  apply(loaded) {
    baseUrl.value = loaded.baseUrl
    credentialKind.value = loaded.credentialKind
    loadCredential(loaded.credentialPresent, loaded.credentialMasked)
    fastMode.value = loaded.fastMode
    skipFastModeOrgCheck.value = loaded.skipFastModeOrgCheck
    skipLogin.value = loaded.skipLogin
    modelDefaults.value = loaded.modelDefaults.map(item => ({ ...item }))
    preview()
  }
})
const { settings, busy: editorBusy, reloadRequired, save } = editor

const connectToProxy = () => {
  if (!editorBusy.value && !reloadRequired.value) return connect()
}

const applyDirectChannel = useDirectChannelFill(
  'claude-code',
  () => editorBusy.value || reloadRequired.value,
  ({ baseUrl: rawUrl, apiKey }) => {
    baseUrl.value = rawUrl
    updateCredential(apiKey)
  }
)

// 从本代理 messages 分组导入 modelDefaults（按 family 归类，导入即替换对应 family）
const importModelDefaultsFromProxy = async () => {
  if (editorBusy.value || reloadRequired.value) return
  return runWithBusy(
    importing,
    async () => {
      const modelIds = await fetchProxyModelIds('messages')
      // 导入时不自动追加 [1m]；1M 支持由用户在每行单独勾选，保留各 family 原有 supports1M 状态
      const imported = buildClaudeCodeModelDefaults(modelIds, false)
      if (imported.length === 0) {
        showToast('模型名不含 fable/opus/sonnet/haiku 关键词，无法按 family 归类导入', 'error')
        return
      }
      // 保留后端返回的 family 顺序（fable/opus/sonnet/haiku），用导入结果覆盖对应 family
      const importedByFamily = new Map(imported.map(item => [item.family, item]))
      modelDefaults.value = modelDefaults.value.map(existing => {
        const matched = importedByFamily.get(existing.family)
        return matched
          ? { family: existing.family, model: matched.model, name: matched.name, supports1M: existing.supports1M }
          : existing
      })
      showToast(`已导入本代理 ${imported.length} 个模型族（已替换对应 family，1M 勾选状态保留）`, 'success')
    },
    importError => {
      showToast(importError instanceof Error ? importError.message : '获取本代理模型列表失败', 'error')
    }
  )
}

const saveSettings = () =>
  save(async current => {
    const response = await clientConfigApi.saveClaudeCodeSettings({
      revision: current.revision,
      baseUrl: baseUrl.value,
      credentialKind: credentialKind.value,
      credentialAction: credentialAction.value,
      credential: credential.value,
      fastMode: fastMode.value,
      skipFastModeOrgCheck: skipFastModeOrgCheck.value,
      skipLogin: skipLogin.value,
      modelDefaults: modelDefaults.value
    })
    return `Claude Code 配置已保存到 ${response.path}`
  })
</script>

<style scoped>
@reference "@/styles/index.css";

.model-default-row + .model-default-row {
  @apply [border-top:1px_solid_color-mix(in_srgb,_var(--foreground)_10%,_transparent)];
}
</style>
