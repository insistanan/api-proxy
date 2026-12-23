<template>
  <div class="settings-page">
    <DraftGuard :dirty="dirtyNames.length > 0" :busy="saving || configTransferEditor.importing.value" />
    <ConfirmDialog v-bind="confirmDialog" />
    <UiAlert v-if="reloadRequired" type="warning" class="mb-4">
      请重新读取{{ reloadScope }}，核对当前生效的配置。{{ loadError }}
      <UiButton :disabled="saving || loading || configTransferEditor.importing.value" @click="requestReload"
        >重新加载</UiButton
      >
    </UiAlert>
    <PageHeader title="设置">
      <span v-if="!loading && dirtyNames.length" class="text-sm text-warning" role="status"
        >未保存 · {{ dirtyNames.join('、') }}</span
      >
    </PageHeader>
    <UiAlert v-if="configReloadError" type="warning" class="mb-4">
      配置文件未能重新加载，网关仍使用上一次有效配置：{{ configReloadError }}
    </UiAlert>

    <div
      class="settings-layout"
      :inert="loading || saving || configTransferEditor.importing.value || reloadRequired"
      :aria-busy="loading || saving || configTransferEditor.importing.value || undefined"
    >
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
        <ConfigTransferSection v-else-if="activeSection === 'export'" :editor="configTransferEditor" />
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
          <BuiltinSkillsSection
            v-else-if="activeSection === 'builtin-skills'"
            :skills="builtinSkillEditors"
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
            v-model="contentSafetyEditor.contentSafety.value"
            :saving="saving"
            :dirty="contentSafetyEditor.dirty.value"
            :notice="contentSafetyEditor.notice.value"
            :conflict="contentSafetyEditor.conflict.value"
            @save="contentSafetyEditor.saveContentSafetySettings"
            @adopt-server="contentSafetyEditor.adoptServerSettings"
            @refresh-conflict="contentSafetyEditor.refreshConflictSnapshot"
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
import { settingsApi } from '@/api/settings'

import GatewaySettingsSection from '@/features/settings/components/GatewaySettingsSection.vue'
import { useGatewaySettings } from '@/features/settings/composables/useGatewaySettings'
import GlobalAISettingsSection from '@/features/settings/components/GlobalAISettingsSection.vue'
import { useGlobalAISettings } from '@/features/settings/composables/useGlobalAISettings'
import { useSearchSettings } from '@/features/settings/composables/useSearchSettings'
import SearchSettingsSection from '@/features/settings/components/SearchSettingsSection.vue'
import BuiltinSkillsSection from '@/features/settings/components/BuiltinSkillsSection.vue'
import { useBuiltinSkillSettings } from '@/features/settings/composables/useBuiltinSkillSettings'
import { builtinSkills } from '@/features/settings/builtinSkills'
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
import { useContentSafetySettings } from '@/features/settings/composables/useContentSafetySettings'
import ConfigTransferSection from '@/features/settings/components/ConfigTransferSection.vue'
import { useConfigTransfer } from '@/features/settings/composables/useConfigTransfer'
import ThemePanel from '@/shared/theme/components/ThemePanel.vue'
import type { SettingsSection, SettingsNotice as Notice } from '@/features/settings/composables/types'
import type { AppSettings, ConfigImportResult } from '@/types'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'

const formRef = ref()
const settingsSections: Array<{ key: SettingsSection; label: string; icon: string }> = [
  { key: 'appearance', label: '外观', icon: 'mdi-eye-dropper' },
  { key: 'network', label: '网络连接', icon: 'mdi-web' },
  { key: 'gateway', label: '请求与日志', icon: 'mdi-text' },
  { key: 'ai', label: '全局 AI', icon: 'mdi-robot-outline' },
  { key: 'search', label: '联网搜索', icon: 'mdi-magnify' },
  { key: 'builtin-skills', label: '内置 Skill 设置', icon: 'mdi-robot-happy-outline' },
  { key: 'content-safety', label: '内容安全', icon: 'mdi-shield-alert' },
  { key: 'disguise', label: '客户端伪装', icon: 'mdi-incognito' },
  { key: 'prompts', label: '通用提示词', icon: 'mdi-text' },
  { key: 'model-suggestions', label: '模型建议', icon: 'mdi-format-list-bulleted' },
  { key: 'schedules', label: '定时任务', icon: 'mdi-calendar-clock' },
  { key: 'extensions', label: 'Skills', icon: 'mdi-puzzle-outline' },
  { key: 'export', label: '导入导出配置', icon: 'mdi-swap-vertical' }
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
// 内置 Skill 统一在「内置 Skill 设置」下管理，新增技能只改 builtinSkills 注册表。
// 多个内置 Skill 共用 ~/.api-proxy/official/connection.json，保存其一时同步另一项的修订号与共享连接状态。
const builtinSkillEditors: Array<
  (typeof builtinSkills)[number] & { editor: ReturnType<typeof useBuiltinSkillSettings> }
> = []
for (const skill of builtinSkills) {
  builtinSkillEditors.push({
    ...skill,
    editor: useBuiltinSkillSettings(skill.id, saving, reloadRequired, (saved, unchangedConnectionRevision) => {
      for (const other of builtinSkillEditors) {
        if (other.id !== skill.id) other.editor.syncSharedConnection(saved, unchangedConnectionRevision)
      }
    })
  })
}
const disguiseEditor = useDisguiseSettings(saving, reloadRequired, activeSection)
const promptsEditor = usePromptSettings(saving, reloadRequired)
const modelSuggestionsEditor = useModelSuggestions(saving, reloadRequired)
const scheduleEditor = useScheduleSettings(saving, reloadRequired)
const extensionsEditor = useExtensionsSettings(saving, reloadRequired)
const contentSafetyEditor = useContentSafetySettings(saving, reloadRequired, () => loading.value)

watch(
  activeSection,
  section => {
    if (section === 'model-suggestions') void modelSuggestionsEditor.load()
    if (section === 'search') void searchEditor.load()
    if (section === 'builtin-skills') for (const { editor } of builtinSkillEditors) void editor.load()
    if (section === 'schedules') void scheduleEditor.load()
  },
  { immediate: true }
)

const proxyEnabled = ref(false)
const proxyUrl = ref('')
const savedProxyUrl = ref('')
const savedProxyEnabled = ref(false)
const notice = ref<Notice>(null)
const normalizedProxyUrl = computed(() => {
  const trimmed = proxyUrl.value.trim()
  if (proxyEnabled.value) return trimmed
  // 关闭开关时保留有效地址；草稿无效时回退到已保存地址，避免隐藏输入框阻塞保存
  return trimmed === '' || validateProxyUrl(trimmed) === true ? trimmed : savedProxyUrl.value
})
const networkDirty = computed(
  () => proxyEnabled.value !== savedProxyEnabled.value || normalizedProxyUrl.value !== savedProxyUrl.value
)
const dirtySections = computed<Record<SettingsSection, boolean>>(() => ({
  appearance: false,
  export: false,
  network: networkDirty.value,
  gateway: gatewayEditor.gatewayDirty.value,
  'content-safety': contentSafetyEditor.dirty.value,
  disguise: disguiseEditor.disguiseDirty.value,
  prompts: promptsEditor.promptsDirty.value,
  'model-suggestions': modelSuggestionsEditor.dirty.value,
  search: searchEditor.dirty.value,
  'builtin-skills': builtinSkillEditors.some(({ editor }) => editor.dirty.value),
  schedules: scheduleEditor.dirty.value,
  extensions: extensionsEditor.extensionsDirty.value,
  ai: globalAIEditor.dirty.value
}))

const dirtyNames = computed(() =>
  settingsSections.filter(({ key }) => dirtySections.value[key]).map(({ label }) => label)
)
const importDrafts = computed(() =>
  settingsSections
    .filter(({ key }) => key !== 'model-suggestions' && dirtySections.value[key])
    .map(({ label }) => label)
)
const independentSections: SettingsSection[] = ['model-suggestions', 'search', 'builtin-skills', 'schedules']
const reloadSection = ref<SettingsSection>()
const reloadScope = computed(() => settingsSections.find(item => item.key === reloadSection.value)?.label)
const configTransferEditor = useConfigTransfer(saving, reloadRequired, importDrafts, askConfirm, applyImported)
// 写入结果不明时，按发起操作的分类重读，不能根据响应到达时打开的页面推断。
watch(
  [saving, configTransferEditor.importing],
  ([submitting, importing]) => {
    if (importing) reloadSection.value = 'export'
    else if (submitting) reloadSection.value = activeSection.value
  },
  { flush: 'sync' }
)

function requestReload() {
  const scope = reloadRequired.value ? reloadSection.value : undefined
  const drafts =
    scope === 'export'
      ? importDrafts.value
      : settingsSections
          .filter(({ key }) => {
            const affected = scope ? key === scope : !independentSections.includes(key)
            return affected && dirtySections.value[key]
          })
          .map(({ label }) => label)
  if (!drafts.length) return loadSettings()
  askConfirm({
    title: '重新加载设置？',
    message: `重新加载会覆盖以下分类未保存的修改：${drafts.join('、')}`,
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

async function applyAppSettings(settings: AppSettings, scope?: SettingsSection) {
  if (
    !settings?.gateway ||
    typeof settings.network?.upstreamProxyUrl !== 'string' ||
    typeof settings.network.upstreamProxyEnabled !== 'boolean' ||
    !settings.ai ||
    !settings.disguise ||
    !Array.isArray(settings.prompts?.entries) ||
    typeof settings.prompts.activeVersion !== 'string' ||
    typeof settings.extensions?.skillsDir !== 'string'
  ) {
    throw new Error('未收到完整的网关设置，请重新加载。')
  }
  if (!settings.contentSafety || !settings.contentSafetyRevision) {
    throw new Error('内容安全设置或版本缺失，请重新加载设置')
  }
  configReloadError.value = settings.configReload?.error ?? ''
  const all = !scope || scope === 'export'
  if (scope === 'disguise' || scope === 'export') {
    if (!(await disguiseEditor.loadDisguiseStatus())) {
      throw new Error(disguiseEditor.disguiseStatusError.value || '客户端伪装状态未能重新读取。')
    }
  }
  if (all || scope === 'gateway') gatewayEditor.applySaved(settings.gateway)
  if (all || scope === 'network') {
    applyNetwork(settings.network.upstreamProxyUrl.trim(), settings.network.upstreamProxyEnabled)
    notice.value = null
  }
  if (all || scope === 'ai') globalAIEditor.applySaved(settings.ai)
  if (all || scope === 'content-safety') {
    contentSafetyEditor.applySaved(settings.contentSafety, settings.contentSafetyRevision)
    contentSafetyEditor.notice.value = null
  }
  if (all || scope === 'disguise') {
    disguiseEditor.applySaved(settings.disguise)
    disguiseEditor.disguiseNotice.value = null
  }
  if (all || scope === 'prompts') promptsEditor.applySaved(settings.prompts.entries, settings.prompts.activeVersion)
  if (all || scope === 'extensions') extensionsEditor.applySaved(settings.extensions.skillsDir)
}

async function reloadIndependentEditors(scope: SettingsSection) {
  const reloadAll = scope === 'export'
  // 模型建议是独立目录，不在配置导入包内。
  if (scope === 'model-suggestions' && !(await modelSuggestionsEditor.load(true))) {
    throw new Error(modelSuggestionsEditor.notice.value?.message ?? '模型建议重新读取失败')
  }
  if ((reloadAll || scope === 'search') && !(await searchEditor.load(true))) {
    throw new Error(`联网搜索设置重新读取失败：${searchEditor.notice.value?.message ?? '请重新加载'}`)
  }
  if (reloadAll || scope === 'builtin-skills') {
    for (const { editor, title } of builtinSkillEditors) {
      if (!(await editor.load(true)))
        throw new Error(`${title}设置重新读取失败：${editor.notice.value?.message ?? '请重新加载'}`)
    }
  }
  if ((reloadAll || scope === 'schedules') && !(await scheduleEditor.load(true))) {
    throw new Error(scheduleEditor.error.value || '定时设置重新读取失败，请重新加载。')
  }
}

async function applyImported(result: ConfigImportResult): Promise<{ refreshed: boolean }> {
  // 保持 reloadRequired 为 true 直到全部独立分区重读完成，确保未保存草稿被导入的新配置覆盖。
  reloadRequired.value = true
  reloadSection.value = 'export'
  loadError.value = ''
  try {
    await applyAppSettings(
      {
        ...result.settings,
        configReload: result.configReload,
        contentSafetyRevision: result.contentSafetyRevision
      },
      'export'
    )
    await reloadIndependentEditors('export')
    reloadRequired.value = false
    return { refreshed: true }
  } catch (error) {
    loadError.value = error instanceof Error ? error.message : '加载设置失败'
    return { refreshed: false }
  }
}

const loadSettings = async () => {
  if (saving.value || loading.value || configTransferEditor.importing.value) return
  loading.value = true
  loadError.value = ''
  try {
    const scope = reloadRequired.value ? reloadSection.value : undefined
    if (!scope || !independentSections.includes(scope)) {
      await applyAppSettings(await settingsApi.getSettings(), scope)
    }
    if (scope) await reloadIndependentEditors(scope)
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

onMounted(() => {
  loadSettings()
})
</script>

<style src="@/features/settings/styles/settings.css"></style>
