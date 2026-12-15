<template>
  <AgentConfigPage
    title="Antigravity CLI 配置"
    tool="antigravity"
    prompt-agent="antigravity"
    class="antigravity-page"
    :editor="editor"
    :save-blocked="!settings?.writable || !dirty"
    @save="saveSettings"
  >
    <template v-if="settings">
      <AgentConfigLocation :label="settings.exists ? '当前配置文件' : '首次保存将创建配置文件'" :path="settings.path">
        <UiBadge :color="settings.writable ? 'success' : 'error'" size="x-small">{{
          settings.writable ? '可写' : '不可写'
        }}</UiBadge>
      </AgentConfigLocation>
      <UiCard class="agent-config-panel mb-4" :inert="busy || reloadRequired || !settings.writable">
        <div class="agent-config-panel-header">
          <div class="agent-config-panel-title">持久配置 · settings.json</div>
        </div>
        <div class="agent-connection p-4 space-y-3">
          <p class="text-sm">
            模型提供方 <strong>{{ parseSettings().modelProvider || '使用客户端默认值' }}</strong>
          </p>
          <p class="text-sm text-muted-foreground">设置 Antigravity CLI 默认模型名称；留空时使用 CLI 自身默认模型。</p>
          <UiInput v-model.trim="model" label="默认模型" placeholder="例如 Gemini 4 Pro (High)" />
          <a
            href="https://antigravity.google/docs/settings/?tab=cli"
            target="_blank"
            rel="noopener noreferrer"
            class="text-sm text-primary underline"
            >查看官方设置说明</a
          >
        </div>
      </UiCard>
      <UiCard class="agent-config-panel mb-5" :inert="busy || reloadRequired">
        <div class="agent-config-panel-header">
          <div class="agent-config-panel-title">临时终端启动</div>
          <UiButton variant="tonal" :loading="connecting" :disabled="!settings.writable" @click="connectToProxy"
            >填入 Gemini 连接</UiButton
          >
        </div>
        <div class="agent-connection p-4 space-y-4">
          <p class="text-sm text-muted-foreground">
            填入连接会将上方 modelProvider 设为 gemini，请先保存配置。地址与密钥仅通过环境变量传入，不写入配置文件。
          </p>
          <p class="text-sm text-warning">
            复制的命令含明文密钥，请勿分享或保留在终端历史中。{{
              shell === 'PowerShell' ? '环境变量保留至此终端会话结束。' : '环境变量仅用于本次 agy 进程。'
            }}
          </p>
          <UiInput v-model.trim="baseUrl" label="Gemini Base URL" placeholder="填写代理根地址，不含 /v1beta" />
          <UiInput v-model="apiKey" label="代理访问密钥" type="password" autocomplete="new-password" />
          <UiSelect v-model="shell" label="终端类型" :items="['PowerShell', 'Bash']" />
          <div v-if="launchCommand" class="space-y-3">
            <pre class="whitespace-pre-wrap break-all rounded bg-muted p-4 text-sm">{{ launchCommandPreview }}</pre>
            <UiButton variant="tonal" prepend-icon="mdi-content-copy" @click="copyCommand"
              >复制含密钥的启动命令</UiButton
            >
          </div>
          <p v-else class="text-sm text-muted-foreground">
            填写地址和访问密钥后生成启动命令。密钥不会保存到 settings.json。
          </p>
        </div>
      </UiCard>
    </template>
  </AgentConfigPage>
</template>

<script setup lang="ts">
import { runWithBusy } from '@/shared/composables/runWithBusy'

import AgentConfigPage from '@/features/clients/components/AgentConfigPage.vue'
import { computed, ref } from 'vue'
import { clientConfigApi } from '@/api/clients'
import { useClientConfig } from '@/features/clients/composables/useClientConfig'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AgentConfigLocation from '@/features/clients/components/AgentConfigLocation.vue'
import { fetchProxyBaseUrl } from '@/features/clients/composables/useProxyProtocolPick'

const settingsText = ref('')
const model = ref('')
const baseUrl = ref('')
const apiKey = ref('')
const shell = ref('PowerShell')
const connecting = ref(false)
const { showToast } = useToast()
const { copyText } = useClipboard()

function parseSettings(): Record<string, unknown> {
  const parsed: unknown = JSON.parse(settingsText.value)
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('配置必须是 JSON 对象')
  return parsed as Record<string, unknown>
}

const editor = useClientConfig({
  read: clientConfigApi.getAntigravitySettings,
  draft: () => [settingsText.value, model.value],
  otherBusy: () => connecting.value,
  loadError: '读取 Antigravity 配置失败',
  apply(loaded) {
    const current = loaded.settings
    model.value = typeof current.model === 'string' ? current.model : ''
    settingsText.value = JSON.stringify(current, null, 2)
  }
})
const { settings, busy, dirty, reloadRequired, save } = editor

async function saveSettings() {
  const draft = parseSettings()
  if (model.value) draft.model = model.value
  else delete draft.model
  settingsText.value = JSON.stringify(draft, null, 2)
  const result = await save(async ({ revision }) => {
    await clientConfigApi.saveAntigravitySettings({ revision, settings: draft })
  })
  if (result === 'saved') showToast('Antigravity CLI 配置已保存', 'success')
}

async function connectToProxy() {
  if (busy.value || reloadRequired.value) return
  return runWithBusy(
    connecting,
    async () => {
      const draft = parseSettings()
      const url = await fetchProxyBaseUrl()
      draft.modelProvider = 'gemini'
      if (model.value) draft.model = model.value
      settingsText.value = JSON.stringify(draft, null, 2)
      baseUrl.value = url.replace(/\/$/, '')
      showToast('已填入地址，请核对 Gemini 配置并在终端启动区填写代理 API 密钥', 'success')
    },
    cause => {
      showToast(cause instanceof Error ? cause.message : '连接本代理失败', 'error')
    }
  )
}

function buildLaunchCommand(key: string) {
  if (shell.value === 'PowerShell') {
    const quote = (value: string) => `'${value.replace(/'/g, "''")}'`
    return `$env:GOOGLE_GEMINI_BASE_URL = ${quote(baseUrl.value)}\n$env:GEMINI_API_KEY = ${quote(key)}\nagy`
  }
  const quote = (value: string) => `'${value.replace(/'/g, `'"'"'`)}'`
  return `GOOGLE_GEMINI_BASE_URL=${quote(baseUrl.value)} GEMINI_API_KEY=${quote(key)} agy`
}

const launchCommand = computed(() => (baseUrl.value && apiKey.value ? buildLaunchCommand(apiKey.value) : ''))
const launchCommandPreview = computed(() => buildLaunchCommand('<代理访问密钥>'))

async function copyCommand() {
  const ok = await copyText(launchCommand.value)
  showToast(ok ? '启动命令已复制' : '复制失败，请检查剪贴板权限', ok ? 'success' : 'error')
}
</script>
