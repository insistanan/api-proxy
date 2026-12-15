<template>
  <div class="agent-config-page">
    <DraftGuard :dirty="draftDirty || promptState.dirty" :busy="busy || promptState.busy" />
    <UiAlert v-if="reloadRequired" type="warning" class="mb-4">{{ clientSettingsReloadNotice }}</UiAlert>
    <AgentConfigHeader :title="title">
      <UiButton
        :variant="refreshVariant"
        prepend-icon="mdi-refresh"
        :loading="loading"
        :disabled="busy"
        @click="requestLoad"
        >刷新</UiButton
      >
      <UiButton
        variant="outlined"
        prepend-icon="mdi-content-save"
        :loading="saving"
        :disabled="saveDisabled"
        @click="emit('save')"
        >保存{{ title }}</UiButton
      >
    </AgentConfigHeader>

    <UiAlert v-if="error" type="error" class="mb-5" :closable="Boolean(promptAgent)" @click:close="error = ''">{{
      error
    }}</UiAlert>
    <ToolInstallBanner :tool="tool" />
    <UiProgress v-if="loading" indeterminate color="primary" class="mb-5" />
    <slot v-if="settings"></slot>

    <AgentPromptCard v-if="promptAgent" :agent="promptAgent" class="mt-5" @draft-state="promptState = $event" />
    <ClientDirtySaveBar
      v-if="promptAgent"
      :target="title"
      :discard-disabled="busy"
      :dirty="draftDirty"
      :saving="saving"
      :disabled="saveDisabled"
      @save="emit('save')"
      @discard="requestLoad"
    />
    <ConfirmDialog v-bind="confirmDialog" />
    <slot name="dialogs"></slot>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import AgentConfigHeader from '@/features/clients/components/AgentConfigHeader.vue'
import AgentPromptCard from '@/features/clients/components/AgentPromptCard.vue'
import ClientDirtySaveBar from '@/features/clients/components/ClientDirtySaveBar.vue'
import ToolInstallBanner from '@/features/clients/components/ToolInstallBanner.vue'
import { clientSettingsReloadNotice, type useClientConfig } from '@/features/clients/composables/useClientConfig'
import { useConfirm } from '@/shared/composables/useConfirm'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import type { AgentPromptAgent } from '@/types'

const props = withDefaults(
  defineProps<{
    title: string
    tool: string
    editor: ReturnType<typeof useClientConfig>
    promptAgent?: AgentPromptAgent
    refreshVariant?: 'text' | 'outlined'
    extraDirty?: boolean
    saveBlocked?: boolean
  }>(),
  { refreshVariant: 'text' }
)
const emit = defineEmits<{ save: [] }>()
const { settings, busy, loading, saving, dirty, error, reloadRequired, load } = props.editor
const promptState = ref({ dirty: false, busy: false })
const draftDirty = computed(() => dirty.value || !!props.extraDirty)
const saveDisabled = computed(() => busy.value || reloadRequired.value || !settings.value || props.saveBlocked)
const { askConfirm, dialog: confirmDialog } = useConfirm()
function requestLoad() {
  if (!draftDirty.value) return load()
  askConfirm({
    title: `重新读取${props.title}？`,
    message: `将放弃${props.title}的未保存修改。独立的提示词草稿不受影响。`,
    confirmText: '放弃并重读',
    action: load
  })
}
</script>
