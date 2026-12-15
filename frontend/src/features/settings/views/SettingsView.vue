<template>
  <div class="settings-page">
    <DraftGuard :dirty="!loading && Object.values(dirtySections).some(Boolean)" :busy="saving" />
    <ConfirmDialog v-bind="confirmDialog" />
    <UiAlert v-if="reloadRequired" type="warning" class="mb-4">
      {{ reloadScope }}已有变更写入，请重新读取核对。{{ loadError }}
      <UiButton :disabled="saving || loading" @click="requestReload">重新加载</UiButton>
    </UiAlert>
    <PageHeader title="设置">
      <span v-if="!loading && dirtyNames.length" class="text-sm text-warning" role="status"
        >未保存 · {{ dirtyNames.join('、') }}</span
      >
    </PageHeader>
    <UiAlert v-if="configReloadError" type="warning" class="mb-4">
      配置文件未能重新加载，网关仍使用上一次有效配置：{{ configReloadError }}
    </UiAlert>

    <div class="settings-layout" :inert="saving || reloadRequired" :aria-busy="saving || undefined">
      <nav class="settings-nav" aria-label="设置分类">
        <label class="settings-mobile-nav">
          <span class="sr-only">设置分类</span>
          <select class="field-surface w-full min-h-10 px-3 text-sm" :value="activeSection" @change="selectSection">
            <option v-for="section in settingsSections" :key="section.key" :value="section.key">
              {{ section.label }}{{ !loading && dirtySections[section.key] ? ' · 未保存' : '' }}
            </option>
          </select>
        </label>
        <UiList v-model:selected="selectedSections" class="settings-desktop-nav" nav>
          <UiListItem
            v-for="section in settingsSections"
            :key="section.key"
            :value="section.key"
            :prepend-icon="section.icon"
            :title="section.label"
            :aria-current="activeSection === section.key ? 'page' : undefined"
          >
            <template #append
              ><span
                v-if="!loading && dirtySections[section.key]"
                class="settings-dirty-dot"
                aria-label="有未保存的修改"
              ></span
            ></template>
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
          <UiAlert type="warning" class="mb-4"
            >文件包含渠道密钥和服务地址。请保存在受信任的位置，不要公开分享。</UiAlert
          >
          <p>
            下载网关当前生效的
            config.json，包含所有协议的渠道、分组，以及网络、请求与日志、内容安全、客户端伪装、通用提示词和 Skills
            目录设置。页面上未保存的修改不会导出。
          </p>
          <p class="mt-2 text-sm text-muted-foreground">
            导出时会移除已退役的意图匹配、语义检测、旧压缩配置和临时调度状态。此文件不包含外观偏好、模型建议、MCP /
            Skills 内容、客户端配置、启动环境变量或数据库；完整迁移需另行备份。
          </p>
          <p class="mt-2 text-sm text-muted-foreground">
            将下载的 <code>config.json</code> 替换到程序运行目录下的 <code>.config/config.json</code> 即可。
          </p>
          <UiAlert v-if="exportNotice" :type="exportNotice.type" class="mt-5">
            {{ exportNotice.message }}
          </UiAlert>
          <div class="settings-actions">
            <UiButton color="primary" prepend-icon="mdi-download" :loading="exporting" @click="downloadConfig"
              >下载 config.json</UiButton
            >
          </div>
        </section>
        <template v-else>
          <UiAlert v-if="loadError && !reloadRequired" type="error" class="mb-5">
            {{ loadError }}
          </UiAlert>

          <div v-if="loading" class="min-h-28 animate-pulse rounded-card bg-muted"></div>
          <UiButton
            v-else-if="loadError"
            v-show="!reloadRequired"
            variant="tonal"
            prepend-icon="mdi-refresh"
            @click="requestReload"
            >重新加载设置</UiButton
          >

          <section v-else-if="activeSection === 'network'" aria-labelledby="network-settings-title">
            <div class="section-heading">
              <div>
                <h2 id="network-settings-title" class="text-lg font-bold">网络连接</h2>
              </div>
            </div>

            <UiForm ref="formRef" @submit.prevent="saveNetworkSettings">
              <SettingRow
                v-model="proxyEnabled"
                title="全局上游代理"
                description="用于网关访问上游服务；单个渠道可选择继承、直连或独立代理。"
                description-class="mt-1"
                switch-label="启用全局上游代理"
                @update:model-value="notice = null"
              />

              <Transition name="ui-expand">
                <div v-if="proxyEnabled" class="proxy-editor">
                  <UiInput
                    v-model="proxyUrl"
                    label="代理地址"
                    placeholder="http://127.0.0.1:7897"
                    prepend-inner-icon="mdi-web"
                    density="comfortable"
                    autocomplete="off"
                    spellcheck="false"
                    :rules="[validateProxyUrl]"
                    :error-messages="notice?.type === 'error' ? notice.message : undefined"
                    class="font-mono"
                    @update:model-value="notice = null"
                  />
                </div>
              </Transition>

              <UiAlert v-if="notice && (!proxyEnabled || notice.type !== 'error')" :type="notice.type" class="mt-5">
                {{ notice.message }}
              </UiAlert>

              <SettingsSaveAction type="submit" :loading="saving" :disabled="!networkDirty"
                >保存网络设置</SettingsSaveAction
              >
            </UiForm>
          </section>

          <GatewaySettingsSection v-else-if="activeSection === 'gateway'" :editor="gatewayEditor" />

          <GlobalAISettingsSection v-else-if="activeSection === 'ai'" :editor="globalAIEditor" :saving="saving" />
          <SearchSettingsSection v-else-if="activeSection === 'search'" :editor="searchEditor" :saving="saving" />
          <OfficialSkillsSection
            v-else-if="activeSection === 'official-skills'"
            :skills="officialEditors"
            :saving="saving"
          />

          <DisguiseSettingsSection v-else-if="activeSection === 'disguise'" :editor="disguiseEditor" />

          <PromptSettingsSection v-else-if="activeSection === 'prompts'" :editor="promptsEditor" />

          <ModelSuggestionsSection v-else-if="activeSection === 'model-suggestions'" :editor="modelSuggestionsEditor" />

          <SchedulesSettingsSection
            v-else-if="activeSection === 'schedules'"
            :editor="scheduleEditor"
            :saving="saving"
          />

          <ExtensionsSettingsSection v-else-if="activeSection === 'extensions'" :editor="extensionsEditor" />

          <ContentSafetySettingsSection
            v-else
            v-model="contentSafety"
            :saving="saving"
            :dirty="contentSafetyDirty"
            :notice="safetyNotice"
            @save="saveContentSafetySettings"
          />
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import SettingRow from '@/features/settings/components/SettingRow.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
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
import GlobalAISettingsSection from '@/features/settings/components/GlobalAISettingsSection.vue'
import { useGlobalAISettings } from '@/features/settings/composables/useGlobalAISettings'
import { useSearchSettings } from '@/features/settings/composables/useSearchSettings'
import SearchSettingsSection from '@/features/settings/components/SearchSettingsSection.vue'
import OfficialSkillsSection from '@/features/settings/components/OfficialSkillsSection.vue'
import { useOfficialSettings } from '@/features/settings/composables/useOfficialSettings'
import { officialSkills } from '@/features/settings/officialSkills'
import DisguiseSettingsSection from '@/features/settings/components/DisguiseSettingsSection.vue'
import { useDisguiseSettings } from '@/features/settings/composables/useDisguiseSettings'
import PromptSettingsSection from '@/features/settings/components/PromptSettingsSection.vue'
import { usePromptSettings } from '@/features/settings/composables/usePromptSettings'
import ModelSuggestionsSection from '@/features/settings/components/ModelSuggestionsSection.vue'
import { useModelSuggestions } from '@/features/settings/composables/useModelSuggestions'
import SchedulesSettingsSection from '@/features/settings/components/SchedulesSettingsSection.vue'
import { useScheduleSettings } from '@/features/settings/composables/useScheduleSettings'
import ExtensionsSettingsSection from '@/features/settings/components/ExtensionsSettingsSection.vue'
import { useExtensionsSettings } from '@/features/settings/composables/useExtensionsSettings'
import ContentSafetySettingsSection from '@/features/settings/components/ContentSafetySettingsSection.vue'
import {
  defaultContentSafety,
  normalizeContentSafety,
  validateContentSafetyForSave
} from '@/features/settings/utils/contentSafetyForm'
import ThemePanel from '@/shared/theme/components/ThemePanel.vue'
import type { SettingsSection, SettingsNotice as Notice } from '@/features/settings/composables/types'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'
import { downloadBlob } from '@/shared/utils/download'

const formRef = ref()
const settingsSections: Array<{ key: SettingsSection; label: string; icon: string }> = [
  { key: 'appearance', label: '外观', icon: 'mdi-eye-dropper' },
  { key: 'network', label: '网络连接', icon: 'mdi-web' },
  { key: 'gateway', label: '请求与日志', icon: 'mdi-text' },
  { key: 'ai', label: '全局 AI', icon: 'mdi-robot-outline' },
  { key: 'search', label: '联网搜索', icon: 'mdi-magnify' },
  { key: 'official-skills', label: '官方 Skill 设置', icon: 'mdi-robot-happy-outline' },
  { key: 'content-safety', label: '内容安全', icon: 'mdi-shield-alert' },
  { key: 'disguise', label: '客户端伪装', icon: 'mdi-incognito' },
  { key: 'prompts', label: '通用提示词', icon: 'mdi-text' },
  { key: 'model-suggestions', label: '模型建议', icon: 'mdi-format-list-bulleted' },
  { key: 'schedules', label: '定时任务', icon: 'mdi-calendar-clock' },
  { key: 'extensions', label: 'Skills', icon: 'mdi-puzzle-outline' },
  { key: 'export', label: '导出配置', icon: 'mdi-download' }
]
const route = useRoute()
const router = useRouter()
const activeSection = computed<SettingsSection>(
  () => settingsSections.find(section => section.key === route.query.section)?.key ?? settingsSections[0].key
)
const selectedSections = computed({
  get: () => [activeSection.value],
  set: (sections: SettingsSection[]) => {
    const section = sections[0]
    if (section) void router.push({ query: { ...route.query, section } })
  }
})
function selectSection(event: Event) {
  selectedSections.value = [(event.target as HTMLSelectElement).value as SettingsSection]
}
const { askConfirm, dialog: confirmDialog } = useConfirm()
const loading = ref(false)
const saving = ref(false)
const reloadRequired = ref(false)
const configReloadError = ref('')
const loadError = ref('')

// 各分区共用保存标记，草稿在独立编辑器中持有；切换分类不丢失未保存内容。
const gatewayEditor = useGatewaySettings(saving, reloadRequired)
const globalAIEditor = useGlobalAISettings(saving, reloadRequired)
const searchEditor = useSearchSettings(saving, reloadRequired)
// 官方 Skill 统一在「官方 Skill 设置」下管理，新增技能只改 officialSkills 注册表。
const officialEditors = officialSkills.map(skill => ({
  ...skill,
  editor: useOfficialSettings(skill.id, saving, reloadRequired)
}))
const disguiseEditor = useDisguiseSettings(saving, reloadRequired, activeSection)
const promptsEditor = usePromptSettings(saving, reloadRequired)
const modelSuggestionsEditor = useModelSuggestions(saving)
const scheduleEditor = useScheduleSettings(saving, reloadRequired)
const extensionsEditor = useExtensionsSettings(saving, reloadRequired)

watch(
  activeSection,
  section => {
    if (section === 'model-suggestions') void modelSuggestionsEditor.load()
    if (section === 'search') void searchEditor.load()
    if (section === 'official-skills') for (const { editor } of officialEditors) void editor.load()
    if (section === 'schedules') void scheduleEditor.load()
  },
  { immediate: true }
)

const proxyEnabled = ref(false)
const proxyUrl = ref('')
const savedProxyUrl = ref('')
const savedProxyEnabled = ref(false)
const contentSafety = ref<ContentSafetySettings>(defaultContentSafety())
const savedContentSafety = ref(JSON.stringify(contentSafety.value))
const notice = ref<Notice>(null)
const safetyNotice = ref<Notice>(null)
const exporting = ref(false)
const exportNotice = ref<Notice>(null)

async function downloadConfig() {
  if (exporting.value) return
  exporting.value = true
  exportNotice.value = null
  try {
    const blob = await settingsApi.exportConfig()
    downloadBlob('config.json', blob)
    exportNotice.value = { type: 'success', message: '已发起浏览器下载。' }
  } catch {
    exportNotice.value = { type: 'error', message: '配置下载失败，请检查服务连接与浏览器下载权限后重试。' }
  } finally {
    exporting.value = false
  }
}
const normalizedProxyUrl = computed(() => {
  const trimmed = proxyUrl.value.trim()
  if (proxyEnabled.value) return trimmed
  // 关闭开关时保留有效地址；草稿无效时回退到已保存地址，避免隐藏输入框阻塞保存
  return trimmed === '' || validateProxyUrl(trimmed) === true ? trimmed : savedProxyUrl.value
})
const networkDirty = computed(
  () => proxyEnabled.value !== savedProxyEnabled.value || normalizedProxyUrl.value !== savedProxyUrl.value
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
  search: searchEditor.dirty.value,
  'official-skills': officialEditors.some(({ editor }) => editor.dirty.value),
  schedules: scheduleEditor.dirty.value,
  extensions: extensionsEditor.extensionsDirty.value,
  ai: globalAIEditor.dirty.value
}))

const dirtyNames = computed(() =>
  settingsSections.filter(({ key }) => dirtySections.value[key]).map(({ label }) => label)
)
const reloadSection = ref<SettingsSection>()
const reloadScope = computed(() => settingsSections.find(item => item.key === reloadSection.value)?.label)
watch(
  reloadRequired,
  required => {
    if (required) reloadSection.value = activeSection.value
  },
  { flush: 'sync' }
)

function requestReload() {
  if (!dirtyNames.value.length) return loadSettings()
  askConfirm({
    title: '重新加载设置？',
    message: `以下分类有修改，请先核对。重新读取会覆盖重新加载的分类草稿。
${dirtyNames.value.join('、')}`,
    confirmText: '重新加载',
    action: loadSettings
  })
}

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
    globalAIEditor.applySaved(settings.ai)
    applyContentSafety(settings.contentSafety)
    if (!settings.disguise) throw new Error('服务端未返回伪装设置，请确认后端版本')
    disguiseEditor.applySaved(settings.disguise)
    await disguiseEditor.loadDisguiseStatus()
    promptsEditor.applySaved(settings.prompts?.entries ?? [], settings.prompts?.activeVersion ?? '')
    extensionsEditor.applySaved(settings.extensions?.skillsDir ?? '')
    if (reloadRequired.value && reloadSection.value === 'search') {
      await searchEditor.load()
      if (!searchEditor.draft.value) throw new Error('联网搜索设置重新读取失败，请重新加载。')
    }
    if (reloadRequired.value && reloadSection.value === 'official-skills') {
      for (const { editor, title } of officialEditors) {
        await editor.load()
        if (!editor.draft.value) throw new Error(`${title}设置重新读取失败，请重新加载。`)
      }
    }
    if (reloadRequired.value && reloadSection.value === 'schedules') {
      await scheduleEditor.load()
      if (scheduleEditor.error.value) throw new Error(scheduleEditor.error.value)
    }
    notice.value = null
    safetyNotice.value = null
    reloadRequired.value = false
  } catch (error) {
    loadError.value = error instanceof Error ? error.message : '加载设置失败'
  } finally {
    loading.value = false
  }
}

const saveNetworkSettings = settingsSaver(
  saving,
  reloadRequired,
  notice
)(
  async () => {
    if (proxyEnabled.value) {
      const { valid } = await formRef.value.validate()
      if (!valid) return
    }
    const saved = await updateSettingsSection(
      'network',
      {
        // 关闭开关时保留已配置的代理地址，后端依据 upstreamProxyEnabled 决定是否生效
        upstreamProxyUrl: normalizedProxyUrl.value,
        upstreamProxyEnabled: proxyEnabled.value
      },
      '网络'
    )
    applyNetwork(saved.upstreamProxyUrl.trim(), saved.upstreamProxyEnabled)
    notice.value = { type: 'success', message: '网络设置已保存' }
  },
  () => loading.value
)

const saveContentSafetySettings = settingsSaver(
  saving,
  reloadRequired,
  safetyNotice
)(
  async () => {
    const settingsToSave = normalizeContentSafety(contentSafety.value)
    settingsToSave.dangerousCmd.aiGate.model = settingsToSave.dangerousCmd.aiGate.model?.trim() ?? ''
    if (settingsToSave.enabled) settingsToSave.sensitiveWord.enabled = false
    const validationError = validateContentSafetyForSave(settingsToSave)
    if (validationError) {
      safetyNotice.value = { type: 'error', message: validationError }
      return
    }
    const saved = await updateSettingsSection('contentSafety', settingsToSave, '内容安全')
    applyContentSafety(saved)
    window.dispatchEvent(
      new CustomEvent('gate-config-changed', {
        detail: {
          enabled: Boolean(saved.enabled && saved.dangerousCmd?.enabled && saved.dangerousCmd?.aiGate?.enabled)
        }
      })
    )
    safetyNotice.value = { type: 'success', message: '内容安全设置已保存' }
  },
  () => loading.value
)

onMounted(() => {
  loadSettings()
})
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
