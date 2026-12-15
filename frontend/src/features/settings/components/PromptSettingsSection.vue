<template>
  <section aria-labelledby="prompts-settings-title">
    <div class="section-heading">
      <div>
        <h2 id="prompts-settings-title" class="text-lg font-bold">通用提示词</h2>
        <!-- 集中维护带版本号的全局提示词，可一键写入各智能体客户端的提示词文件 -->
      </div>
      <UiBadge v-if="savedActiveVersion" size="small" color="success" label>
        <UiIcon start size="12">mdi-check-circle</UiIcon>
        生效版本 · {{ savedActiveVersion }}
      </UiBadge>
    </div>

    <p v-if="savedActiveVersion !== promptActiveVersion" class="mb-3 text-sm text-warning">
      保存后生效 · {{ promptActiveVersion || '不指定版本' }}
    </p>
    <UiAlert v-if="promptNotice" :type="promptNotice.type" class="mb-5">
      {{ promptNotice.message }}
    </UiAlert>

    <div class="prompt-version-bar flex flex-wrap items-center gap-3 mb-5">
      <UiSelect
        v-model="selectedPromptEntry"
        :items="promptEntries"
        :item-title="promptEntryTitle"
        return-object
        label="编辑版本"
        class="prompt-version-select"
      />
      <UiButton size="small" variant="tonal" color="primary" prepend-icon="mdi-plus" @click="addPromptVersion">
        新建版本
      </UiButton>
      <UiButton
        size="small"
        variant="tonal"
        color="success"
        prepend-icon="mdi-check-circle"
        :disabled="!selectedPromptEntry || promptActiveVersion === selectedPromptEntry.version"
        @click="setActivePromptVersion"
      >
        设为生效版本
      </UiButton>
      <UiButton
        size="small"
        variant="tonal"
        color="primary"
        prepend-icon="mdi-robot"
        :loading="applyToAllBusy"
        :disabled="!selectedPromptEntry || applyToAllBusy"
        @click="askApplyToAllAgents"
      >
        应用到所有 Agent
      </UiButton>
      <UiButton
        size="small"
        variant="text"
        color="error"
        prepend-icon="mdi-delete"
        :disabled="!selectedPromptEntry"
        @click="askRemovePromptVersion"
      >
        删除版本
      </UiButton>
    </div>

    <p class="text-xs text-muted-foreground -mt-2 mb-5">
      保存版本库不会修改客户端文件。「应用到所有 Agent」会把当前正文（含未保存修改）立即写入 Claude
      Code、Codex、OpenCode、pi、DSH、Antigravity 的全局提示词文件。
    </p>

    <template v-if="selectedPromptEntry">
      <div class="grid grid-cols-12 gap-4">
        <UiInput
          v-model.trim="selectedPromptEntry.version"
          class="min-w-0 col-span-12 sm:col-span-4"
          label="版本号"
          density="comfortable"
          placeholder="例如 v1、2026-09"
          hide-details
        />
        <UiInput
          v-model.trim="selectedPromptEntry.note"
          class="min-w-0 col-span-12 sm:col-span-8"
          label="备注（可选）"
          density="comfortable"
          placeholder="该版本的说明"
          hide-details
        />
      </div>
      <UiTextarea
        v-model="selectedPromptEntry.content"
        label="提示词内容"
        rows="14"
        auto-grow
        max-rows="28"
        class="mt-4 prompt-content-editor"
        spellcheck="false"
      />
      <div class="text-xs text-muted-foreground mt-1">
        更新时间：{{ formatPromptTime(selectedPromptEntry.updatedAt) }}（保存后刷新）
      </div>
    </template>

    <EmptyState
      v-else
      variant="panel"
      icon="mdi-file-cog-outline"
      title="尚未创建任何版本"
      description="点击“新建版本”开始维护通用提示词，保存后会同步给各客户端。"
    />

    <SettingsSaveAction :loading="saving" :disabled="!promptsDirty" @click="savePromptSettings"
      >保存通用提示词</SettingsSaveAction
    >
  </section>
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts">
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import type { usePromptSettings } from '@/features/settings/composables/usePromptSettings'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { useConfirm } from '@/shared/composables/useConfirm'

const props = defineProps<{ editor: ReturnType<typeof usePromptSettings> }>()
const { askConfirm, dialog: confirmDialog } = useConfirm()
const {
  promptEntries,
  savedActiveVersion,
  promptActiveVersion,
  selectedPromptEntry,
  promptNotice,
  promptEntryTitle,
  promptsDirty,
  formatPromptTime,
  addPromptVersion,
  setActivePromptVersion,
  applyToAllAgents,
  applyToAllBusy,
  savePromptSettings,
  saving
} = props.editor

// 删除版本属于不可恢复操作，确认弹窗由组件统一渲染，composable 只负责状态变更。
const askRemovePromptVersion = () => {
  const entry = selectedPromptEntry.value
  if (!entry) return
  askConfirm({
    message: `删除版本「${entry.version || '（未命名）'}」？删除后不可恢复。`,
    confirmText: '删除',
    action: () => props.editor.removePromptVersion()
  })
}

// 批量写入会覆盖全部 Agent 的提示词文件，先明确列出目标再执行。
const askApplyToAllAgents = () => {
  const entry = selectedPromptEntry.value
  if (!entry) return
  if (!entry.content.trim()) {
    void applyToAllAgents()
    return
  }
  askConfirm({
    message: `将版本「${entry.version || '（未命名）'}」的当前内容写入 Claude Code、Codex、OpenCode、pi、DSH、Antigravity 的全局提示词文件？原文件会自动保存 .bak 备份。`,
    confirmText: '全部写入',
    action: () => applyToAllAgents()
  })
}
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
