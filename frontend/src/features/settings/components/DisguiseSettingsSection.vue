<template>
  <section aria-labelledby="disguise-settings-title">
    <div class="section-heading">
      <div>
        <h2 id="disguise-settings-title" class="text-lg font-bold">客户端伪装</h2>
      </div>
    </div>

    <!-- 全局伪装：每个入口协议单选一个客户端身份 -->
    <div class="setting-row">
      <div class="setting-copy">
        <div class="text-base font-medium">全局伪装身份</div>
        <div class="text-sm text-muted-foreground">
          与渠道页顶部快捷菜单同步。渠道设为「继承全局设置」时，按所属入口协议使用对应行的身份；Gemini 入口固定伪装为 Antigravity CLI。
        </div>
      </div>
      <div class="grid w-full max-w-xl grid-cols-2 gap-3">
        <UiSelect
          v-for="protocol in disguiseProtocols"
          :key="protocol"
          :model-value="identities[protocol]"
          :items="protocol === 'gemini' ? antigravityOnlyItems : identityItems"
          item-title="title"
          item-value="value"
          :label="protocolLabels[protocol]"
          :loading="disguiseToggleLoading === protocol"
          :disabled="protocol === 'gemini' || !disguiseInfo || disguiseToggleLoading !== null"
          variant="outlined"
          density="comfortable"
          @update:model-value="handleIdentityChange(protocol, $event)"
        />
      </div>
    </div>

    <hr class="border-0 border-t border-border my-4" />

    <UiForm ref="disguiseFormRef" @submit.prevent="saveDisguiseSettings">
      <div class="setting-row">
        <div class="setting-copy">
          <div class="text-base font-medium">自动跟随官方最新版本</div>
          <div class="text-sm text-muted-foreground">开启后，版本号留空的 Claude Code / Codex / OpenCode 定时跟随 npm，Antigravity 跟随官方 GitHub Releases；填写版本号后固定使用该版本</div>
        </div>
        <UiSwitch v-model="disguiseAutoUpdate" color="primary" inset hide-details aria-label="自动跟随官方最新版本" />
      </div>

      <template v-for="field in versionFields" :key="field.version">
        <hr class="border-0 border-t border-border my-4" />
        <div class="disguise-section">
          <div class="text-base font-medium font-bold mb-2">{{ field.title }}</div>
          <div class="text-sm text-muted-foreground mb-4">
            当前生效版本：<code>{{ disguiseInfo?.[field.effective] ?? '尚未读取' }}</code>
            <span v-if="field.latest && disguiseInfo?.[field.latest]" class="ml-3">
              ({{ field.latestLabel }}: <code>{{ disguiseInfo[field.latest] }}</code>)
            </span>
          </div>
          <div class="flex items-center gap-3">
            <UiInput
              v-model="versions[field.version]"
              :label="field.label"
              :placeholder="field.placeholder"
              prepend-inner-icon="mdi-tag"
              variant="outlined"
              density="comfortable"
              autocomplete="off"
              spellcheck="false"
              :rules="[disguiseVersionRule]"
            />
            <UiButton
              :disabled="!disguiseInfo?.[field.latest]"
              variant="tonal"
              color="primary"
              @click="fillLatestVersion(field.version, field.latest)"
            >
              填入最新版本
            </UiButton>
          </div>
          <div v-if="field.version === 'antigravityVersion'" class="text-sm text-muted-foreground mt-3 space-y-2">
            <p>Antigravity 伪装会清洗其它客户端的系统提示词指纹，再注入身份段；用户消息和工具定义保持原样。</p>
            <p v-if="disguiseInfo?.antigravityPrompt.source === 'builtin'">身份提示词：内置内容（尚未取得与生效版本匹配的归档）。</p>
            <p v-else-if="disguiseInfo?.antigravityPrompt.version">
              身份提示词版本：<code>{{ disguiseInfo.antigravityPrompt.version }}</code> ·
              <a :href="disguiseInfo.antigravityPrompt.source" target="_blank" rel="noopener noreferrer" class="text-primary underline">phistory 来源</a>
            </p>
            <p>开启自动跟随后，每 6 小时按生效版本同步 phistory 身份段；关闭后可点击「检查最新版本」手动同步。归档未收录或查询失败时显示错误，不混用其它版本。</p>
          </div>
        </div>
      </template>

      <hr class="border-0 border-t border-border my-4" />
      <div class="disguise-section">
        <div class="flex items-center gap-2 mb-2">
          <div class="text-base font-medium font-bold">身份指纹规则</div>
          <UiTooltip content-class="max-w-[min(560px,calc(100vw-32px))] max-h-80 overflow-y-auto">
            <template #activator>
              <UiIcon
                icon="mdi-information-outline"
                class="text-muted-foreground cursor-help"
                :size="18"
                aria-label="查看内置身份指纹规则"
              />
            </template>
            <div class="space-y-2">
              <p>
                伪装为 Antigravity 时，后端按顺序尝试以下内置正则（只匹配 system 块开头），命中即替换开场白并停止；
                你保存的自定义规则追加在内置规则之后，用于补充新指纹。
              </p>
              <code
                v-for="pattern in disguiseInfo?.builtinIdentityPatterns ?? []"
                :key="pattern"
                class="block whitespace-pre-wrap break-all rounded bg-muted/60 px-2 py-1 text-[11px] leading-5"
              >
                {{ pattern }}
              </code>
            </div>
          </UiTooltip>
        </div>
        <div class="text-sm text-muted-foreground mb-4">
          伪装为 Antigravity 时用于识别并中和其它 Agent 的系统提示词开场白，每行一条 Go 正则，与内置规则叠加生效。
          上游客户端改版导致 429 时，在此补充新指纹并保存即可，无需重新编译；保存后立即生效。
          未识别到开场白时后端日志会出现「检测到未识别的身份开场白」告警，可据此提取新规则。
        </div>
        <UiTextarea
          v-model="identityPatternsText"
          label="自定义身份指纹正则（每行一条）"
          placeholder="(?i)^[ \t\r\n]*You are Example Agent, built by Example Corp\."
          variant="outlined"
          density="comfortable"
          auto-grow
          rows="4"
          spellcheck="false"
        />
      </div>

      <div class="mt-4">
        <UiButton variant="tonal" :loading="disguiseChecking || disguiseInfo?.sync.syncing" @click="refreshDisguiseVersions">
          检查最新版本
        </UiButton>
        <div class="text-sm text-muted-foreground mt-2">
          Claude Code 上次查询成功：{{ formatSyncTime(disguiseInfo?.sync.claudeLastSuccessAt) }}
          <br />
          Codex 上次查询成功：{{ formatSyncTime(disguiseInfo?.sync.codexLastSuccessAt) }}
          <br />
          Antigravity 上次查询成功：{{ formatSyncTime(disguiseInfo?.sync.antigravityLastSuccessAt) }}
          <br />
          OpenCode 上次查询成功：{{ formatSyncTime(disguiseInfo?.sync.opencodeLastSuccessAt) }}
        </div>
      </div>
      <UiAlert v-if="disguiseStatusError" type="error" variant="tonal" density="compact" class="mt-4">
        {{ disguiseStatusError }}
      </UiAlert>
      <UiAlert v-if="disguiseInfo?.sync.antigravityPromptError" type="warning" variant="tonal" class="mt-4">
        {{ disguiseInfo.sync.antigravityPromptError }}
      </UiAlert>
      <UiAlert v-if="disguiseInfo?.sync.claudeError || disguiseInfo?.sync.codexError || disguiseInfo?.sync.antigravityError || disguiseInfo?.sync.opencodeError" type="warning" variant="tonal" density="compact" class="mt-4">
        <div v-if="disguiseInfo?.sync.claudeError">Claude Code：{{ disguiseInfo.sync.claudeError }}</div>
        <div v-if="disguiseInfo?.sync.codexError">Codex：{{ disguiseInfo.sync.codexError }}</div>
        <div v-if="disguiseInfo?.sync.antigravityError">Antigravity：{{ disguiseInfo.sync.antigravityError }}</div>
        <div v-if="disguiseInfo?.sync.opencodeError">OpenCode：{{ disguiseInfo.sync.opencodeError }}</div>
        查询失败时保留上次成功结果。
      </UiAlert>

      <UiAlert v-if="disguiseNotice" :type="disguiseNotice.type" variant="tonal" density="compact" class="mt-5">
        {{ disguiseNotice.message }}
      </UiAlert>

      <div class="settings-actions">
        <UiButton
          type="submit"
          color="primary"
          prepend-icon="mdi-content-save"
          :loading="saving"
          :disabled="!disguiseDirty"
        >
          保存伪装设置
        </UiButton>
      </div>
    </UiForm>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import {
  CLIENT_DISGUISE_PROTOCOLS,
  CLIENT_DISGUISE_PROTOCOL_LABELS,
  CLIENT_IDENTITY_OPTIONS,
  type ClientDisguiseIdentity,
  type ClientDisguiseProtocol
} from '@/types'
import type { useDisguiseSettings } from '@/features/settings/composables/useDisguiseSettings'

const props = defineProps<{ editor: ReturnType<typeof useDisguiseSettings> }>()
const {
  disguiseFormRef,
  versions,
  identityPatternsText,
  disguiseAutoUpdate,
  identities,
  disguiseToggleLoading,
  setClientDisguiseIdentity,
  disguiseNotice,
  disguiseInfo,
  disguiseStatusError,
  disguiseChecking,
  disguiseVersionRule,
  formatSyncTime,
  disguiseDirty,
  refreshDisguiseVersions,
  saveDisguiseSettings,
  saving
} = props.editor

const disguiseProtocols = CLIENT_DISGUISE_PROTOCOLS
const protocolLabels = CLIENT_DISGUISE_PROTOCOL_LABELS
const identityItems = CLIENT_IDENTITY_OPTIONS.map(option => ({ title: option.label, value: option.value }))
// Gemini 入口固定伪装为 Antigravity CLI，只展示不可切换的单项。
const antigravityOnlyItems = [{ title: 'Antigravity', value: 'antigravity' }]

function handleIdentityChange(protocol: ClientDisguiseProtocol, identity: unknown) {
  // Gemini 入口固定伪装为 Antigravity CLI，忽略任何切换请求。
  if (protocol === 'gemini') return
  if (typeof identity === 'string') void setClientDisguiseIdentity(protocol, identity as ClientDisguiseIdentity)
}

const versionFields = [
  { version: 'claudeCodeVersion', effective: 'effectiveClaudeVersion', latest: 'latestClaudeVersion', latestLabel: 'npm 最新', title: 'Claude Code 伪装', label: 'Claude Code 伪装版本号', placeholder: '留空则自动跟随最新版本' },
  { version: 'codexVersion', effective: 'effectiveCodexVersion', latest: 'latestCodexVersion', latestLabel: 'npm 最新', title: 'Codex / GPT 伪装', label: 'Codex 伪装版本号', placeholder: '留空则自动跟随最新版本' },
  { version: 'antigravityVersion', effective: 'effectiveAntigravityVersion', latest: 'latestAntigravityVersion', latestLabel: '官方 Releases 最新', title: 'Antigravity 伪装', label: 'Antigravity 伪装版本号', placeholder: '留空则跟随内置默认或官方最新版本' },
  { version: 'opencodeVersion', effective: 'effectiveOpenCodeVersion', latest: 'latestOpenCodeVersion', latestLabel: 'npm 最新', title: 'OpenCode 伪装', label: 'OpenCode 伪装版本号', placeholder: '留空则自动跟随最新版本' }
] as const

function fillLatestVersion(version: typeof versionFields[number]['version'], latest: typeof versionFields[number]['latest']) {
  const value = disguiseInfo.value?.[latest]
  if (value) versions[version] = value
}
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
