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
    <p v-if="settings?.runtime.privacyDefaultsPending" class="mb-4 text-sm text-warning" role="status">
      部分隐私与后台选项尚未配置，已按最少上报和后台调用预选。保存后才会写入，请先核对下方开关。
    </p>

    <div :inert="editorBusy || reloadRequired" class="grid min-w-0 gap-5">
      <UiCard class="settings-card agent-config-panel">
        <div class="agent-config-panel-header">
          <h2 class="agent-config-panel-title">代理连接</h2>
        </div>
        <hr class="border-0 border-t border-border" />
        <div class="agent-connection p-4">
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
            <UiSwitch v-model="skipLogin" label="跳过首次登录引导" hint="不影响 API 鉴权" />
          </div>
        </div>
      </UiCard>

      <template v-if="runtime && settings">
        <UiCard class="settings-card agent-config-panel">
          <div class="agent-config-panel-header">
            <div>
              <h2 class="agent-config-panel-title">上下文与自动压缩</h2>
              <div class="agent-config-panel-subtitle">
                代理精简模式预设 200K 上下文、85%
                自动压缩，并禁用非必要流量（含自动更新）、插件市场自动注册、标题和提示建议。
              </div>
            </div>
            <div class="agent-config-panel-actions">
              <UiButton size="small" variant="tonal" color="secondary" @click="applyPreset">应用代理精简模式</UiButton>
            </div>
          </div>
          <div class="grid gap-4 border-t border-border p-4">
            <div class="flex flex-wrap items-center gap-x-4 gap-y-1">
              <UiSwitch v-model="runtime.disable1M" label="禁止 1M 扩展" />
              <UiButton size="small" variant="text" @click="useDefaultWindows">窗口跟随客户端</UiButton>
            </div>
            <div class="grid gap-3 md:grid-cols-2">
              <UiInput
                v-model.trim="runtime.maxContextTokens"
                inputmode="numeric"
                label="自定义模型上下文（Token）"
                placeholder="不覆盖模型窗口"
                hint="适用于未识别的代理模型。超过 200K 请先关闭「禁止 1M 扩展」，并确认上游支持。"
                persistent-hint
              />
              <div>
                <UiInput
                  v-model.trim="runtime.autoCompactPercent"
                  inputmode="numeric"
                  label="自动压缩比例（%）"
                  placeholder="跟随客户端"
                  hint="填写 1–100 的整数。以客户端的自动压缩窗口为基准，实际触发可能提前。"
                  persistent-hint
                  @update:model-value="clearFixedWindow"
                />
                <p v-if="runtime.autoCompactWindow" class="mt-1 text-xs text-warning">
                  已有固定窗口 {{ runtime.autoCompactWindow }}，修改比例将移除该固定值。
                </p>
                <p v-if="runtime.nativeCompactWindow" class="mt-1 text-xs text-warning">
                  客户端已设全局或分模型压缩窗口，请用 /autocompact 核对比例基准。
                </p>
                <p v-if="settings.runtime.compactDefaultPending" class="mt-1 text-xs text-muted-foreground">
                  默认预选 85%，保存后生效。
                </p>
                <p
                  v-if="!windowError && !settings.compactDisabled && estimatedTokens != null"
                  class="mt-1 text-xs text-muted-foreground"
                  role="status"
                >
                  按所填上下文估算约 {{ formatNumber(estimatedTokens) }} Token
                </p>
                <UiButton size="small" variant="text" @click="useDefaultPercent">使用 85% 动态压缩</UiButton>
              </div>
            </div>
            <div class="flex flex-wrap gap-2">
              <UiButton
                v-for="size in [128, 200, 256, 400, 512, 1000]"
                :key="size"
                size="small"
                :variant="runtime.maxContextTokens === String(size * 1000) ? 'tonal' : 'outlined'"
                :disabled="runtime.disable1M && size > 200"
                @click="runtime.maxContextTokens = String(size * 1000)"
                >{{ size === 1000 ? '1M' : `${size}K` }}</UiButton
              >
            </div>
            <p v-if="settings.compactDisabled" class="text-sm text-warning">
              配置文件中已停用自动压缩或未知模型的主动压缩，请检查 DISABLE_COMPACT 和
              CLAUDE_CODE_DISABLE_UNKNOWN_MODEL_WINDOW_ENFORCEMENT。
            </p>
            <p v-if="windowError" class="text-sm text-destructive" role="alert">{{ windowError }}</p>
            <p v-else-if="!runtime.maxContextTokens && !runtime.disable1M" class="text-sm text-muted-foreground">
              未限制窗口。Claude Code 2.1.323 起，未识别的模型即使没有 [1m] 后缀也可能使用 1M。
            </p>
          </div>
        </UiCard>

        <UiCard class="settings-card agent-config-panel">
          <div class="agent-config-panel-header">
            <div>
              <h2 class="agent-config-panel-title">模型与推理</h2>
              <div class="agent-config-panel-subtitle">
                留空跟随客户端。勾选仅追加 [1m] 后缀，不勾选不代表限制为 200K。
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
          <div class="border-t border-border p-4">
            <div class="grid gap-3 md:grid-cols-3">
              <UiInput v-model.trim="runtime.model" label="默认模型" placeholder="别名或模型 ID，如 opus" />
              <UiInput
                v-model.trim="runtime.subagentModel"
                label="子代理默认模型"
                placeholder="别名或模型 ID，如 haiku"
              />
              <UiSelect v-model="runtime.effortLevel" label="推理强度" :items="effortOptions" placeholder="跟随模型" />
            </div>
            <p v-if="settings.modelOverride" class="mt-2 text-sm text-warning">
              ANTHROPIC_MODEL 已覆盖默认模型：{{ settings.modelOverride }}
            </p>
            <p v-if="settings.effortOverride" class="mt-2 text-sm text-warning">
              CLAUDE_CODE_EFFORT_LEVEL 已覆盖推理强度：{{ settings.effortOverride }}
            </p>
            <div
              v-for="item in modelDefaults"
              :key="item.family"
              class="grid grid-cols-12 gap-3 py-3 model-default-row"
              role="group"
              :aria-label="familyTitle(item.family)"
            >
              <div class="min-w-0 col-span-12 md:col-span-2 flex items-center sm:pt-5">
                <UiBadge :color="familyColor(item.family)" label>{{ familyTitle(item.family) }}</UiBadge>
              </div>
              <UiInput
                v-model.trim="item.model"
                class="min-w-0 col-span-12 md:col-span-5"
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
                <UiCheckbox
                  v-model="item.supports1M"
                  :disabled="!item.supports1M && (!item.model || blocks1M)"
                  label="声明 1M"
                  density="compact"
                  hide-details
                  color="primary"
                />
              </div>
            </div>
            <p class="text-xs text-muted-foreground">
              Haiku 也用于部分后台任务。可单独填写上游支持的轻量模型标识，避免与主模型共用同一路由。
            </p>
          </div>
        </UiCard>

        <UiCard class="settings-card agent-config-panel">
          <div class="agent-config-panel-header">
            <div>
              <h2 class="agent-config-panel-title">隐私与后台请求</h2>
              <div class="agent-config-panel-subtitle">
                禁用非必要流量也会停用自动更新和远程控制。模型请求、WebFetch 域名安全检查及第三方工具不受此开关限制。
              </div>
            </div>
          </div>
          <div class="border-t border-border p-4">
            <UiSwitch v-model="runtime.disableTraffic" label="禁用非必要流量" hint="开启后保留下列单项偏好" />
            <div class="grid gap-x-4 sm:grid-cols-2 lg:grid-cols-4">
              <UiSwitch
                v-for="option in privacyOptions"
                :key="option.key"
                :model-value="runtime.disableTraffic || runtime[option.key]"
                :disabled="runtime.disableTraffic"
                :label="option.label"
                @update:model-value="runtime[option.key] = $event"
              />
            </div>
            <div class="mt-3 grid gap-x-4 border-t border-border pt-3 sm:grid-cols-2">
              <UiSwitch v-model="runtime.disableMarketplace" label="禁止自动注册官方插件市场" />
              <UiSwitch v-model="runtime.disableAttribution" label="省略系统提示中的客户端归属信息" />
              <UiSwitch v-model="runtime.disableTitle" label="停止自动生成终端标题" />
              <UiSwitch v-model="runtime.disableSuggestions" label="关闭下一条提示建议" />
            </div>
          </div>
        </UiCard>
      </template>

      <UiCard class="settings-card agent-config-panel">
        <div class="agent-config-panel-header">
          <div>
            <h2 class="agent-config-panel-title">Fast 模式</h2>
            <div class="agent-config-panel-subtitle">需要上游支持。关闭后仍可在会话内用 /fast 临时开启。</div>
          </div>
        </div>
        <div class="border-t border-border p-4 flex flex-wrap items-center gap-x-6 gap-y-2">
          <UiSwitch v-model="fastMode" label="新会话默认开启 Fast 模式" />
          <UiSwitch v-model="skipFastModeOrgCheck" label="跳过 Fast 模式可用性检查" hint="仅影响客户端检查" />
        </div>
      </UiCard>
    </div>
  </AgentConfigPage>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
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
import UiSelect from '@/shared/ui/select/Select.vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import type { ClaudeCodeModelDefault, ClaudeCodeRuntime } from '@/types'
import { clientConfigApi } from '@/api/clients'
import { buildClaudeCodeModelDefaults } from '@/features/clients/utils/proxyModelImport'
import { useDirectChannelFill, useProxyConnection } from '@/features/clients/composables/useProxyProtocolPick'
import { fetchProxyModelIds } from '@/features/clients/services/client-config'
import { useToast } from '@/shared/composables/useToast'
import { formatNumber } from '@/shared/utils/format'
import {
  DEFAULT_COMPACT_PERCENT,
  claudeWindowError,
  compactEstimate,
  limitsClaude1M,
  proxyPreset,
  runtimeChanges
} from '@/features/clients/utils/claudeRuntime'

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
const runtime = ref<ClaudeCodeRuntime>()
const effortOptions = [
  { title: '跟随模型', value: '' },
  ...['low', 'medium', 'high', 'xhigh', 'max'].map(value => ({ title: value, value }))
]
const privacyOptions = [
  { key: 'disableTelemetry', label: '禁用使用遥测' },
  { key: 'disableErrors', label: '禁用错误上报' },
  { key: 'disableFeedback', label: '禁用反馈命令' },
  { key: 'disableSurvey', label: '禁用满意度调查' }
] as const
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
    modelDefaults.value,
    runtime.value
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
    runtime.value = { ...loaded.runtime }
    preview()
  }
})
const { settings, busy: editorBusy, reloadRequired, save } = editor
const blocks1M = computed(() => runtime.value && limitsClaude1M(runtime.value))
const windowError = computed(
  () => runtime.value && claudeWindowError(runtime.value, modelDefaults.value, settings.value?.modelOverride)
)

function applyPreset() {
  if (!runtime.value) return
  const preset = proxyPreset(runtime.value, modelDefaults.value)
  runtime.value = preset.runtime
  modelDefaults.value = preset.models
  showToast('已更新草稿并取消模型的 1M 声明，请核对后保存。', 'info')
}

const estimatedTokens = computed(() => (runtime.value ? compactEstimate(runtime.value) : null))

function clearFixedWindow() {
  if (runtime.value) runtime.value.autoCompactWindow = ''
}

function useDefaultPercent() {
  if (!runtime.value) return
  clearFixedWindow()
  runtime.value.autoCompactPercent = DEFAULT_COMPACT_PERCENT
}

function useDefaultWindows() {
  if (!runtime.value) return
  Object.assign(runtime.value, {
    disable1M: false,
    maxContextTokens: '',
    autoCompactWindow: '',
    autoCompactPercent: ''
  })
}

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

const importModelDefaultsFromProxy = async () => {
  if (editorBusy.value || reloadRequired.value) return
  return runWithBusy(
    importing,
    async () => {
      const modelIds = await fetchProxyModelIds('messages')
      const imported = buildClaudeCodeModelDefaults(modelIds, false)
      if (imported.length === 0) {
        showToast('模型名不含 fable/opus/sonnet/haiku 关键词，无法按模型族导入', 'error')
        return
      }
      const importedByFamily = new Map(imported.map(item => [item.family, item]))
      modelDefaults.value = modelDefaults.value.map(existing => {
        const matched = importedByFamily.get(existing.family)
        return matched ? { ...existing, model: matched.model.replace(/\[1m\]$/i, ''), name: matched.name } : existing
      })
      showToast(`已导入 ${imported.length} 个模型族，保留原有 1M 勾选状态`, 'success')
    },
    importError => {
      showToast(importError instanceof Error ? importError.message : '获取本代理模型列表失败', 'error')
    }
  )
}

const saveSettings = () =>
  save(async current => {
    if (!runtime.value) throw new Error('请重新加载 Claude Code 配置')
    if (windowError.value) throw new Error(windowError.value)
    const response = await clientConfigApi.saveClaudeCodeSettings({
      revision: current.revision,
      baseUrl: baseUrl.value,
      credentialKind: credentialKind.value,
      credentialAction: credentialAction.value,
      credential: credential.value,
      fastMode: fastMode.value,
      skipFastModeOrgCheck: skipFastModeOrgCheck.value,
      skipLogin: skipLogin.value,
      runtime: runtimeChanges(current.runtime, runtime.value),
      modelDefaults: modelDefaults.value
    })
    return `Claude Code 配置已保存到 ${response.path}，请重启客户端。`
  })
</script>

<style scoped>
@reference "@/styles/index.css";

.model-default-row + .model-default-row {
  @apply [border-top:1px_solid_color-mix(in_srgb,_var(--foreground)_10%,_transparent)];
}
</style>
