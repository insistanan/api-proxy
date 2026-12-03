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
          与渠道页顶部快捷菜单同步。渠道设为「继承全局设置」时，按所属入口协议使用对应行的身份。
        </div>
      </div>
      <div class="grid w-full max-w-xl grid-cols-2 gap-3">
        <UiSelect
          v-for="protocol in disguiseProtocols"
          :key="protocol"
          :model-value="identities[protocol]"
          :items="identityItems"
          item-title="title"
          item-value="value"
          :label="protocolLabels[protocol]"
          :loading="disguiseToggleLoading === protocol"
          :disabled="!disguiseInfo || disguiseToggleLoading !== null"
          variant="outlined"
          density="comfortable"
          @update:modelValue="handleIdentityChange(protocol, $event)"
        />
      </div>
    </div>

    <hr class="border-0 border-t border-border my-4" />

    <UiForm ref="disguiseFormRef" @submit.prevent="saveDisguiseSettings">
      <div class="setting-row">
        <div class="setting-copy">
          <div class="text-base font-medium">自动跟随官方最新版本</div>
          <div class="text-sm text-muted-foreground">开启后，若未指定自定义版本，代理将定时从 npm 获取官方发布的最新版本自动伪装</div>
        </div>
        <UiSwitch v-model="disguiseAutoUpdate" color="primary" inset hide-details aria-label="自动跟随官方最新版本" />
      </div>

      <template v-for="field in versionFields" :key="field.version">
        <hr class="border-0 border-t border-border my-4" />
        <div class="disguise-section">
          <div class="text-base font-medium font-bold mb-2">{{ field.title }}</div>
          <div class="text-sm text-muted-foreground mb-4">
            当前生效版本：<code>{{ disguiseInfo?.[field.effective] ?? '尚未读取' }}</code>
            <span v-if="disguiseInfo?.[field.latest]" class="ml-3">
              (npm 最新: <code>{{ disguiseInfo[field.latest] }}</code>)
            </span>
          </div>
          <div class="flex items-center gap-3">
            <UiInput
              v-model="versions[field.version]"
              :label="field.label"
              :placeholder="disguiseAutoUpdate ? '留空则自动跟随最新版本' : '留空则使用内置默认版本'"
              prepend-inner-icon="mdi-tag"
              variant="outlined"
              density="comfortable"
              autocomplete="off"
              spellcheck="false"
              :rules="[disguiseVersionRule]"
            />
            <UiButton
              v-if="disguiseInfo?.[field.latest]"
              variant="tonal"
              color="primary"
              @click="versions[field.version] = disguiseInfo[field.latest]"
            >
              填入最新版本
            </UiButton>
          </div>
        </div>
      </template>

      <div class="mt-4">
        <UiButton variant="tonal" :loading="disguiseChecking || disguiseInfo?.sync.syncing" @click="refreshDisguiseVersions">
          检查最新版本
        </UiButton>
        <div class="text-sm text-muted-foreground mt-2">
          Claude Code 上次查询成功：{{ formatSyncTime(disguiseInfo?.sync.claudeLastSuccessAt) }}
          <br />
          Codex 上次查询成功：{{ formatSyncTime(disguiseInfo?.sync.codexLastSuccessAt) }}
        </div>
      </div>
      <UiAlert v-if="disguiseStatusError" type="error" variant="tonal" density="compact" class="mt-4">
        {{ disguiseStatusError }}
      </UiAlert>
      <UiAlert v-if="disguiseInfo?.sync.claudeError || disguiseInfo?.sync.codexError" type="warning" variant="tonal" density="compact" class="mt-4">
        <div v-if="disguiseInfo?.sync.claudeError">Claude Code：{{ disguiseInfo.sync.claudeError }}</div>
        <div v-if="disguiseInfo?.sync.codexError">Codex：{{ disguiseInfo.sync.codexError }}</div>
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

function handleIdentityChange(protocol: ClientDisguiseProtocol, identity: unknown) {
  if (typeof identity === 'string') void setClientDisguiseIdentity(protocol, identity as ClientDisguiseIdentity)
}

const versionFields = [
  { version: 'claudeCodeVersion', effective: 'effectiveClaudeVersion', latest: 'latestClaudeVersion', title: 'Claude Code 伪装', label: 'Claude Code 伪装版本号' },
  { version: 'codexVersion', effective: 'effectiveCodexVersion', latest: 'latestCodexVersion', title: 'Codex / GPT 伪装', label: 'Codex 伪装版本号' }
] as const
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
