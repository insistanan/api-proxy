<template>
  <div class="agent-config-page antigravity-page">
    <DraftGuard :dirty="dirty" :busy="busy" />
    <UiAlert v-if="reloadRequired" type="warning" class="mb-4">{{ clientSettingsReloadNotice }}</UiAlert>
    <AgentConfigHeader title="Antigravity CLI 配置">
      <UiButton variant="text" prepend-icon="mdi-refresh" :loading="loading" :disabled="busy" @click="loadSettings()">刷新</UiButton>
      <UiButton color="primary" prepend-icon="mdi-content-save" :loading="saving" :disabled="busy || reloadRequired || !settings?.writable || !dirty" @click="saveSettings">保存配置</UiButton>
    </AgentConfigHeader>
    <ToolInstallBanner tool="antigravity" class="mb-5" />
    <UiAlert v-if="error" type="error" class="mb-5">{{ error }}</UiAlert>
    <UiProgress v-if="loading" indeterminate class="mb-5" />
    <template v-if="settings">
      <AgentConfigLocation :label="settings.exists ? '当前配置文件' : '首次保存将创建配置文件'" :path="settings.path">
        <UiBadge :color="settings.writable ? 'success' : 'error'" size="x-small">{{ settings.writable ? '可写' : '不可写' }}</UiBadge>
      </AgentConfigLocation>
      <UiCard class="agent-config-panel mb-5" :inert="busy || reloadRequired" elevation="0">
        <div class="agent-config-panel-header">
          <div class="agent-config-panel-title">Gemini 代理连接</div>
          <UiButton variant="tonal" :loading="connecting" :disabled="!settings.writable" @click="connectToProxy">连接本代理</UiButton>
        </div>
        <div class="p-5 space-y-4">
          <p class="text-sm text-muted-foreground">连接按钮将配置中的 modelProvider 设为 gemini。保存后，在终端执行下面的命令启动 agy；接口地址与密钥通过环境变量传入，仅用于这次终端会话。</p>
          <UiInput v-model.trim="baseUrl" label="Gemini Base URL" placeholder="填写代理根地址，不含 /v1beta" />
          <UiInput v-model="apiKey" label="代理访问密钥" type="password" autocomplete="new-password" />
          <UiSelect v-model="shell" label="终端类型" :items="['PowerShell', 'Bash']" />
          <div v-if="launchCommand" class="space-y-3">
            <pre class="whitespace-pre-wrap break-all rounded bg-muted p-4 text-sm">{{ launchCommandPreview }}</pre>
            <UiButton variant="tonal" prepend-icon="mdi-content-copy" @click="copyCommand">复制启动命令</UiButton>
          </div>
          <p v-else class="text-sm text-muted-foreground">填写地址和访问密钥后生成启动命令。密钥不会保存到 settings.json。</p>
        </div>
      </UiCard>
      <UiCard class="agent-config-panel" :inert="busy || reloadRequired || !settings.writable" elevation="0">
        <div class="agent-config-panel-header"><div class="agent-config-panel-title">CLI 设置</div></div>
        <div class="p-5 space-y-3">
          <p class="text-sm text-muted-foreground">编辑官方 settings.json；保留不需要调整的字段。保存前会检查文件是否被外部修改，并备份原文件。</p>
          <UiTextarea v-model="settingsText" label="settings.json" rows="16" spellcheck="false" />
          <a href="https://antigravity.google/docs/settings/?tab=cli" target="_blank" rel="noopener noreferrer" class="text-sm text-primary underline">查看官方设置说明</a>
        </div>
      </UiCard>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { clientConfigApi } from '@/api/clients'
import type { AntigravitySettings } from '@/types'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'
import { useAuthStore } from '@/shared/stores/auth'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AgentConfigHeader from '@/features/clients/components/AgentConfigHeader.vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import ToolInstallBanner from '@/features/clients/components/ToolInstallBanner.vue'
import { clientSettingsReloadNotice, useClientSettingsSave } from '@/features/clients/composables/useClientSettingsSave'
import { fetchProxyBaseUrl } from '@/features/clients/composables/useProxyProtocolPick'

const settings = ref<AntigravitySettings | null>(null)
const settingsText = ref('')
const baseUrl = ref('')
const apiKey = ref('')
const shell = ref('PowerShell')
const loading = ref(false)
const saving = ref(false)
const connecting = ref(false)
const error = ref('')
const busy = computed(() => loading.value || saving.value || connecting.value)
const { dirty, markSaved } = useDraftSnapshot(() => settingsText.value)
const { showToast } = useToast()
const { copyText } = useClipboard()
const { reloadRequired, reportSaveError, confirmReloaded, requireReload } = useClientSettingsSave(markSaved, showToast)

function parseSettings(): Record<string, unknown> {
  const parsed: unknown = JSON.parse(settingsText.value)
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('配置必须是 JSON 对象')
  return parsed as Record<string, unknown>
}

async function loadSettings(afterSave = false) {
  if (busy.value && !afterSave) return
  loading.value = true
  error.value = ''
  try {
    const loaded = await clientConfigApi.getAntigravitySettings()
    settings.value = loaded
    settingsText.value = JSON.stringify(loaded.settings, null, 2)
    markSaved()
    confirmReloaded()
  } catch (cause) {
    if (afterSave) requireReload()
    error.value = cause instanceof Error ? cause.message : '读取 Antigravity 配置失败'
  } finally {
    loading.value = false
  }
}

async function saveSettings() {
  if (busy.value || reloadRequired.value || !settings.value) return
  saving.value = true
  try {
    await clientConfigApi.saveAntigravitySettings({ revision: settings.value.revision, settings: parseSettings() })
    markSaved()
    await loadSettings(true)
    if (!reloadRequired.value) showToast('Antigravity 配置已保存', 'success')
  } catch (cause) {
    reportSaveError(cause)
  } finally {
    saving.value = false
  }
}

async function connectToProxy() {
  if (busy.value || reloadRequired.value) return
  connecting.value = true
  try {
    const draft = parseSettings()
    const url = await fetchProxyBaseUrl()
    draft.modelProvider = 'gemini'
    settingsText.value = JSON.stringify(draft, null, 2)
    baseUrl.value = url.replace(/\/$/, '')
    apiKey.value = useAuthStore().apiKey || ''
    showToast('已填入代理连接，请保存配置后复制启动命令', 'success')
  } catch (cause) {
    showToast(cause instanceof Error ? cause.message : '连接本代理失败', 'error')
  } finally {
    connecting.value = false
  }
}

function buildLaunchCommand(key: string) {
  if (shell.value === 'PowerShell') {
    const quote = (value: string) => `'${value.replace(/'/g, "''")}'`
    return `$env:GOOGLE_GEMINI_BASE_URL = ${quote(baseUrl.value)}\n$env:GEMINI_API_KEY = ${quote(key)}\nagy`
  }
  const quote = (value: string) => `'${value.replace(/'/g, `'"'"'`)}'`
  return `GOOGLE_GEMINI_BASE_URL=${quote(baseUrl.value)} GEMINI_API_KEY=${quote(key)} agy`
}

const launchCommand = computed(() => baseUrl.value && apiKey.value ? buildLaunchCommand(apiKey.value) : '')
const launchCommandPreview = computed(() => buildLaunchCommand('<代理访问密钥>'))

async function copyCommand() {
  const ok = await copyText(launchCommand.value)
  showToast(ok ? '启动命令已复制' : '复制失败，请检查剪贴板权限', ok ? 'success' : 'error')
}

onMounted(() => loadSettings())
</script>
