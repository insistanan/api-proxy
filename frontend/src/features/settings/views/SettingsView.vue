<template>
  <div class="settings-page">
    <DraftGuard :dirty="!loading && Object.values(dirtySections).some(Boolean)" :busy="saving" />
    <UiAlert v-if="reloadRequired" type="warning" class="mb-4">变更已写入，请重新加载核对后再编辑。<UiButton :disabled="saving || loading" @click="loadSettings">重新加载</UiButton></UiAlert>
    <PageHeader title="设置" description="按分类管理全局配置；切换分类会保留当前页面内的未保存修改。" />
    <UiAlert v-if="configReloadError" type="warning" class="mb-4">
      配置文件未能重新加载，网关仍使用上一次有效配置：{{ configReloadError }}
    </UiAlert>

    <div class="settings-layout" :inert="saving || reloadRequired" :aria-busy="saving || undefined">
      <nav class="settings-nav" aria-label="设置分类">
        <UiList v-model:selected="selectedSections" nav mandatory density="compact" bg-color="transparent">
          <UiListItem v-for="section in settingsSections" :key="section.key" :value="section.key" :prepend-icon="section.icon" :title="section.label" :aria-current="activeSection === section.key ? 'page' : undefined">
            <template #append><span v-if="!loading && dirtySections[section.key]" class="settings-dirty-dot" aria-label="有未保存的修改"></span></template>
          </UiListItem>
        </UiList>
      </nav>

      <div class="settings-content">
        <section v-if="activeSection === 'appearance'" aria-labelledby="appearance-title">
          <h2 id="appearance-title" class="mb-5 text-lg font-semibold">外观</h2>
          <ThemePanel />
        </section>
        <section v-else-if="activeSection === 'export'" aria-labelledby="export-title">
          <h2 id="export-title" class="mb-5 text-lg font-semibold">导出配置</h2>
          <p>下载网关当前生效的 config.json，包含所有协议的渠道、分组，以及网络、请求与日志、内容安全、客户端伪装、通用提示词和 Skills 目录设置。页面上未保存的修改不会导出。</p>
          <p class="mt-2 text-sm text-muted-foreground">导出时会移除已退役的意图匹配、语义检测、旧压缩配置和临时调度状态。此文件不包含外观偏好、模型建议、MCP / Skills 内容、客户端配置、启动环境变量或数据库；完整迁移需另行备份。</p>
          <p class="mt-2 text-sm text-muted-foreground">将下载的 <code>config.json</code> 替换到程序运行目录下的 <code>.config/config.json</code> 即可。文件包含渠道密钥，请妥善保管。</p>
          <UiAlert v-if="exportNotice" :type="exportNotice.type" variant="tonal" density="compact" class="mt-5">
            {{ exportNotice.message }}
          </UiAlert>
          <div class="settings-actions">
            <UiButton color="primary" prepend-icon="mdi-download" :loading="exporting" @click="downloadConfig">下载 config.json</UiButton>
          </div>
        </section>
        <template v-else>
        <UiAlert v-if="loadError" type="error" variant="tonal" density="compact" class="mb-5">
          {{ loadError }}
        </UiAlert>

        <div v-if="loading" class="min-h-28 animate-pulse rounded-card bg-muted"  ></div>
        <UiButton v-else-if="loadError" variant="tonal" prepend-icon="mdi-refresh" @click="loadSettings">重新加载设置</UiButton>

        <section v-else-if="activeSection === 'network'" aria-labelledby="network-settings-title">
          <div class="section-heading">
            <div>
              <h2 id="network-settings-title" class="text-lg font-bold">网络</h2>
            </div>
          </div>

          <UiForm ref="formRef" @submit.prevent="saveNetworkSettings">
            <div class="setting-row">
              <div class="setting-copy">
                <div class="text-base font-medium">全局上游代理</div>
                <div class="text-sm text-muted-foreground mt-1">用于网关访问上游服务；单个渠道可选择继承、直连或独立代理。</div>
              </div>
              <UiSwitch v-model="proxyEnabled" color="primary" inset hide-details aria-label="启用全局上游代理" />
            </div>

            <Transition name="ui-expand">
              <div v-if="proxyEnabled" class="proxy-editor">
                <UiInput
                  v-model="proxyUrl"
                  label="代理地址"
                  placeholder="http://127.0.0.1:7897"
                  prepend-inner-icon="mdi-web"
                  variant="outlined"
                  density="comfortable"
                  autocomplete="off"
                  spellcheck="false"
                  :rules="[validateProxyUrl]"
                />
              </div>
            </Transition>

            <UiAlert v-if="notice" :type="notice.type" variant="tonal" density="compact" class="mt-5">
              {{ notice.message }}
            </UiAlert>

            <div class="settings-actions">
              <UiButton type="submit" color="primary" prepend-icon="mdi-content-save" :loading="saving" :disabled="!networkDirty">
                保存网络设置
              </UiButton>
            </div>
          </UiForm>
        </section>

        <GatewaySettingsSection v-else-if="activeSection === 'gateway'" :editor="gatewayEditor" />

        <DisguiseSettingsSection v-else-if="activeSection === 'disguise'" :editor="disguiseEditor" />

        <PromptSettingsSection v-else-if="activeSection === 'prompts'" :editor="promptsEditor" />

        <ModelSuggestionsSection v-else-if="activeSection === 'model-suggestions'" :editor="modelSuggestionsEditor" />

        <ExtensionsSettingsSection v-else-if="activeSection === 'extensions'" :editor="extensionsEditor" />

        <ContentSafetySettingsSection
          v-else
          v-model="contentSafety"
          :saving="saving"
          :dirty="contentSafetyDirty"
          :notice="notice"
          @save="saveContentSafetySettings"
        />
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import UiList from '@/shared/ui/navigation/List.vue'
import UiListItem from '@/shared/ui/navigation/ListItem.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { validateProxyUrl } from '@/shared/utils/proxyUrl'
import { useRoute, useRouter } from 'vue-router'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import type { ContentSafetySettings } from '@/types'
import { settingsApi } from '@/api/settings'

import GatewaySettingsSection from '@/features/settings/components/GatewaySettingsSection.vue'
import { useGatewaySettings } from '@/features/settings/composables/useGatewaySettings'
import DisguiseSettingsSection from '@/features/settings/components/DisguiseSettingsSection.vue'
import { useDisguiseSettings } from '@/features/settings/composables/useDisguiseSettings'
import PromptSettingsSection from '@/features/settings/components/PromptSettingsSection.vue'
import { usePromptSettings } from '@/features/settings/composables/usePromptSettings'
import ModelSuggestionsSection from '@/features/settings/components/ModelSuggestionsSection.vue'
import { useModelSuggestions } from '@/features/settings/composables/useModelSuggestions'
import ExtensionsSettingsSection from '@/features/settings/components/ExtensionsSettingsSection.vue'
import { useExtensionsSettings } from '@/features/settings/composables/useExtensionsSettings'
import ContentSafetySettingsSection from '@/features/settings/components/ContentSafetySettingsSection.vue'
import { defaultContentSafety, normalizeContentSafety, validateContentSafetyForSave } from '@/features/settings/utils/contentSafetyForm'
import ThemePanel from '@/shared/theme/components/ThemePanel.vue'
import type { SettingsSection, SettingsNotice as Notice } from '@/features/settings/composables/types'
import { reportSettingsSaveError, requireSavedSection } from '@/features/settings/composables/reportSettingsSaveError'

const formRef = ref()
const settingsSections: Array<{ key: SettingsSection; label: string; icon: string }> = [
  { key: 'appearance', label: '外观', icon: 'mdi-eye-dropper' },
  { key: 'network', label: '网络连接', icon: 'mdi-web' },
  { key: 'gateway', label: '请求与日志', icon: 'mdi-text' },
  { key: 'content-safety', label: '内容安全', icon: 'mdi-shield-alert' },
  { key: 'disguise', label: '客户端伪装', icon: 'mdi-incognito' },
  { key: 'prompts', label: '通用提示词', icon: 'mdi-text' },
  { key: 'model-suggestions', label: '模型建议', icon: 'mdi-format-list-bulleted' },
  { key: 'extensions', label: 'Skills', icon: 'mdi-puzzle-outline' },
  { key: 'export', label: '导出配置', icon: 'mdi-download' }
]
const route = useRoute()
const router = useRouter()
const activeSection = computed<SettingsSection>(() => settingsSections.find(section => section.key === route.query.section)?.key ?? settingsSections[0].key)
const selectedSections = computed({
  get: () => [activeSection.value],
  set: (sections: SettingsSection[]) => {
    const section = sections[0]
    if (section) void router.push({ query: { ...route.query, section } })
  }
})
const loading = ref(false)
const saving = ref(false)
const reloadRequired = ref(false)
const configReloadError = ref('')
const loadError = ref('')

// 各分区共用保存标记，草稿在独立编辑器中持有；切换分类不丢失未保存内容。
const gatewayEditor = useGatewaySettings(saving, reloadRequired)
const disguiseEditor = useDisguiseSettings(saving, reloadRequired, activeSection)
const promptsEditor = usePromptSettings(saving, reloadRequired)
const modelSuggestionsEditor = useModelSuggestions(saving)
const extensionsEditor = useExtensionsSettings(saving, reloadRequired, activeSection)

watch(activeSection, section => {
  if (section === 'model-suggestions') void modelSuggestionsEditor.load()
}, { immediate: true })

const proxyEnabled = ref(false)
const proxyUrl = ref('')
const savedProxyUrl = ref('')
const savedProxyEnabled = ref(false)
const contentSafety = ref<ContentSafetySettings>(defaultContentSafety())
const savedContentSafety = ref('')
const notice = ref<Notice>(null)
const exporting = ref(false)
const exportNotice = ref<Notice>(null)

async function downloadConfig() {
  if (exporting.value) return
  exporting.value = true
  exportNotice.value = null
  try {
    const blob = await settingsApi.exportConfig()
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    try {
      link.href = url
      link.download = 'config.json'
      document.body.appendChild(link)
      link.click()
      exportNotice.value = { type: 'success', message: '已发起浏览器下载。' }
    } finally {
      link.remove()
      window.setTimeout(() => URL.revokeObjectURL(url), 0)
    }
  } catch (error) {
    exportNotice.value = { type: 'error', message: '导出失败：' + (error instanceof Error ? error.message : String(error)) }
  } finally {
    exporting.value = false
  }
}
const normalizedProxyUrl = computed(() => (proxyEnabled.value ? proxyUrl.value.trim() : ''))
const networkDirty = computed(() =>
  proxyEnabled.value !== savedProxyEnabled.value || normalizedProxyUrl.value !== savedProxyUrl.value
)
const contentSafetyDirty = computed(() => JSON.stringify(contentSafety.value) !== savedContentSafety.value)
const dirtySections = computed<Record<SettingsSection, boolean>>(() => ({
  appearance: false,
  export: false,
  network: networkDirty.value,
  gateway: gatewayEditor.gatewayDirty.value,
  'content-safety': contentSafetyDirty.value,
  disguise: disguiseEditor.disguiseDirty.value,
  prompts: promptsEditor.promptsDirty.value,
  'model-suggestions': modelSuggestionsEditor.dirty.value,
  extensions: extensionsEditor.extensionsDirty.value
}))

function applyNetwork(url: string, enabled: boolean) {
  savedProxyUrl.value = url
  savedProxyEnabled.value = enabled
  proxyUrl.value = url
  proxyEnabled.value = enabled
}

function applyContentSafety(saved: ContentSafetySettings) {
  contentSafety.value = normalizeContentSafety(saved)
  savedContentSafety.value = JSON.stringify(contentSafety.value)
}

const loadSettings = async () => {
  if (saving.value || loading.value) return
  loading.value = true
  loadError.value = ''
  try {
    const settings = await settingsApi.getSettings()
    configReloadError.value = settings.configReload?.error ?? ''
    if (!settings.gateway) throw new Error('服务端未返回请求与日志设置，请确认后端版本')
    gatewayEditor.applySaved(settings.gateway)
    applyNetwork(settings.network?.upstreamProxyUrl?.trim() || '', settings.network?.upstreamProxyEnabled ?? false)
    applyContentSafety(settings.contentSafety)
    if (!settings.disguise) throw new Error('服务端未返回伪装设置，请确认后端版本')
    disguiseEditor.applySaved(settings.disguise)
    await disguiseEditor.loadDisguiseStatus()
    promptsEditor.applySaved(settings.prompts?.entries ?? [], settings.prompts?.activeVersion ?? '')
    extensionsEditor.applySaved(settings.extensions?.skillsDir ?? '', settings.extensions?.skillsRepoUrl ?? '')
    reloadRequired.value = false
    if (activeSection.value === 'extensions') {
      await extensionsEditor.loadGitStatus()
    }
  } catch (error) {
    loadError.value = error instanceof Error ? error.message : '加载设置失败'
  } finally {
    loading.value = false
  }
}

const saveNetworkSettings = async () => {
  if (saving.value || loading.value || reloadRequired.value) return
  saving.value = true
  notice.value = null
  try {
    if (proxyEnabled.value) {
      const { valid } = await formRef.value.validate()
      if (!valid) return
    }
    const settings = await settingsApi.updateSettings({
      network: {
        // 提交规范化值：开关关闭时同步清空地址，避免后端残留旧代理地址强制生效
        upstreamProxyUrl: normalizedProxyUrl.value,
        upstreamProxyEnabled: proxyEnabled.value
      }
    })
    const saved = requireSavedSection(settings.network, '网络')
    applyNetwork(saved.upstreamProxyUrl.trim(), saved.upstreamProxyEnabled)
    notice.value = { type: 'success', message: '网络设置已保存' }
  } catch (error) {
    notice.value = reportSettingsSaveError(error, reloadRequired)
  } finally {
    saving.value = false
  }
}

const saveContentSafetySettings = async () => {
  if (saving.value || loading.value || reloadRequired.value) return
  notice.value = null
  const settingsToSave = normalizeContentSafety(contentSafety.value)
  settingsToSave.dangerousCmd.aiGate.model = settingsToSave.dangerousCmd.aiGate.model?.trim() ?? ''
  if (settingsToSave.enabled) settingsToSave.sensitiveWord.enabled = false
  const validationError = validateContentSafetyForSave(settingsToSave)
  if (validationError) {
    notice.value = { type: 'error', message: validationError }
    return
  }

  saving.value = true
  try {
    const settings = await settingsApi.updateSettings({ contentSafety: settingsToSave })
    const saved = requireSavedSection(settings.contentSafety, '内容安全')
    applyContentSafety(saved)
    window.dispatchEvent(new CustomEvent('gate-config-changed', {
      detail: { enabled: Boolean(saved.enabled && saved.dangerousCmd?.enabled && saved.dangerousCmd?.aiGate?.enabled) }
    }))
    notice.value = { type: 'success', message: '内容安全设置已保存' }
  } catch (error) {
    notice.value = reportSettingsSaveError(error, reloadRequired)
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  loadSettings()
})
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
