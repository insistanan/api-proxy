<template>
  <UiCard class="settings-card agent-config-panel agent-prompt-card">
    <div class="agent-config-panel-header">
      <div>
        <div class="agent-config-panel-title flex items-center gap-2">
          <UiIcon size="18">mdi-text</UiIcon>
          全局提示词 · {{ info?.displayName || agent }}
          <UiBadge v-if="statusChip" :color="statusChip.color" size="x-small" label>
            <UiIcon size="12">{{ statusChip.icon }}</UiIcon>
            {{ statusChip.text }}
          </UiBadge>
        </div>
        <div class="agent-config-panel-subtitle">
          {{ subtitle }}
        </div>
      </div>
      <div class="agent-config-panel-actions flex gap-1">
        <UiButton
          variant="text"
          prepend-icon="mdi-refresh"
          :loading="loading"
          :disabled="busy || editing"
          @click="load()"
          >刷新</UiButton
        >
        <UiButton
          v-if="!editing"
          variant="text"
          prepend-icon="mdi-pencil"
          :disabled="busy || !!loadError || !info || !info.writable || !!info.readError"
          @click="startEdit"
        >
          编辑
        </UiButton>
      </div>
    </div>
    <hr class="border-0 border-t border-border" />
    <div class="p-4 p-5">
      <UiAlert v-if="loadError" type="error" class="mb-4">{{ loadError }}</UiAlert>

      <div class="prompt-file-path mb-4">
        <code>{{ info?.path || '路径不可用' }}</code>
        <span v-if="info" class="text-xs text-muted-foreground ml-2">
          {{
            info.exists
              ? `${formatBytes(info.sizeBytes)} · 更新于 ${formatTime(info.updatedAt)}`
              : '尚未创建，保存后将创建该文件'
          }}
        </span>
      </div>

      <template v-if="editing">
        <UiTextarea
          v-model="draft"
          :label="`编辑 ${info?.displayName} 提示词`"
          :disabled="busy"
          auto-grow
          rows="10"
          max-rows="24"
          class="prompt-editor mb-3"
          spellcheck="false"
        />
        <div v-if="saveError" class="text-xs text-destructive mb-3">
          {{ saveError }}
        </div>
        <div class="flex gap-2">
          <UiButton
            color="primary"
            prepend-icon="mdi-content-save"
            :loading="activeWrite === 'edit'"
            :disabled="loading || activeWrite === 'version'"
            @click="save"
            >保存提示词</UiButton
          >
          <UiButton variant="text" :disabled="activeWrite === 'edit'" @click="cancelEdit">取消</UiButton>
        </div>
      </template>

      <template v-else>
        <div v-if="info?.readError" class="text-xs text-destructive mb-3">{{ info.readError }}</div>
        <pre v-else-if="info && !loadError" class="prompt-preview">{{
          info?.content || '（提示词文件为空或尚未创建）'
        }}</pre>
      </template>

      <template v-if="!editing && info && !loadError">
        <hr class="border-0 border-t border-border my-5" />

        <!-- 一键配置提示词：把设置页维护的通用提示词版本写入该文件 -->
        <div class="flex items-center gap-2 mb-2">
          <UiIcon size="18">mdi-lightning-bolt</UiIcon>
          <span class="text-sm font-medium font-bold">从通用提示词写入文件</span>
        </div>
        <UiAlert v-if="versionsError" type="error"
          >{{ versionsError }}<UiButton variant="text" @click="loadPromptVersions">重新读取版本</UiButton></UiAlert
        >
        <div v-else-if="promptEntries.length === 0" class="text-sm text-muted-foreground">
          尚未维护通用提示词版本，请先前往
          <router-link to="/settings?section=prompts">设置 · 通用提示词</router-link> 创建。
        </div>
        <template v-else>
          <div class="flex flex-wrap items-center gap-3">
            <UiSelect
              v-model="selectedVersion"
              :items="promptVersionItems"
              item-title="title"
              item-value="value"
              label="通用提示词版本"
              class="prompt-version-select"
            />
            <UiButton
              color="primary"
              variant="tonal"
              prepend-icon="mdi-download"
              :loading="activeWrite === 'version'"
              :disabled="busy || !!loadError || !info?.writable || !selectedVersion || !!info?.readError"
              @click="applyPromptVersion"
            >
              写入该版本
            </UiButton>
          </div>
          <div class="text-xs text-muted-foreground mt-2">
            写入会整体替换 ${info.value.path}（原文件自动保存 .bak 备份）{{ activeVersionHint }}
          </div>
          <div v-if="applyError" class="text-xs text-destructive mt-2">
            {{ applyError }}
          </div>
        </template>
      </template>
    </div>
  </UiCard>
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
// 智能体客户端配置页"全局提示词"卡片：
// 读取并展示各智能体的全局提示词文件
// （如 Claude Code 的 CLAUDE.md、Antigravity 的 GEMINI.md、其余客户端约定的 AGENTS.md），
// 支持就地编辑保存（写入失败如只读 / 权限不足时显式展示错误详情），
// 以及把设置页维护的通用提示词版本一键写入该文件。
// 状态自管（同 ToolInstallBanner 的先例），不进 store——数据只服务于本卡片。
import { computed, onMounted, ref, watch } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'

import { ApiError, apiErrorText } from '@/shared/services/http'
import type { AgentPromptAgent, AgentPromptFile, PromptEntry } from '@/types'
import { clientConfigApi } from '@/api/clients'
import { settingsApi } from '@/api/settings'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import { formatBytes } from '@/shared/utils/format'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'

const props = defineProps<{
  /** 智能体标识，须在后端白名单内：claude-code / codex / opencode / pi / pi-roam / dsh */
  agent: AgentPromptAgent
}>()
const emit = defineEmits<{
  'draft-state': [state: { dirty: boolean; busy: boolean }]
  saved: []
}>()

const loading = ref(false)
const activeWrite = ref<'edit' | 'version'>()
const { askConfirm, dialog: confirmDialog } = useConfirm()
const info = ref<AgentPromptFile | null>(null)
const loadError = ref('')
const saveError = ref('')

const editing = ref(false)
const draft = ref('')
const originalDraft = ref('')
const editRevision = ref('')

// 一键配置提示词：把设置页维护的通用提示词版本写入该文件
// activeVersion 是设置页标记的生效版本号（展示提示用）
const promptEntries = ref<PromptEntry[]>([])
const activeVersion = ref('')
const selectedVersion = ref('')
const applyError = ref('')
const versionsError = ref('')
const busy = computed(() => loading.value || activeWrite.value !== undefined)
const promptReads = useLatestLoad(loading)
const versionReads = useLatestLoad()
watch(
  () => ({ dirty: editing.value && draft.value !== originalDraft.value, busy: busy.value }),
  state => emit('draft-state', state),
  { immediate: true }
)

const statusChip = computed(() => {
  if (!info.value || loadError.value) return null
  if (info.value.readError) return { color: 'error', icon: 'mdi-alert-circle-outline', text: '读取失败' }
  if (!info.value.writable) return { color: 'error', icon: 'mdi-alert-circle-outline', text: '不可写' }
  if (!info.value.exists) return { color: 'warning', icon: 'mdi-plus', text: '未创建' }
  return { color: 'success', icon: 'mdi-check-circle', text: '已生效' }
})

const subtitle = computed(() => {
  if (loading.value) return '正在读取…'
  if (!info.value) return '该智能体的全局提示词文件'
  if (!info.value.writable) return '文件不可写（可能只读或无写入权限），只能查看'
  return '查看与编辑该智能体的全局提示词文件'
})

const promptVersionItems = computed(() =>
  promptEntries.value.map(entry => ({
    title: entry.version + (entry.note ? ` · ${entry.note}` : ''),
    value: entry.version
  }))
)

// 生效版本提示：展示设置页标记的生效版本，帮助发现误选旧版本
const activeVersionHint = computed(() => {
  const active = promptEntries.value.find(entry => entry.version === activeVersion.value)
  return active ? `；当前生效版本为「${active.version}」` : ''
})

const formatTime = (millis: number): string => formatDateTimeOr(millis, '未知')

const load = async (afterWrite = false) => {
  if (loading.value || (!afterWrite && (busy.value || editing.value))) return
  loadError.value = ''
  return promptReads.run(
    signal => clientConfigApi.getAgentPrompt(props.agent, signal),
    loaded => {
      info.value = loaded
    },
    error => {
      loadError.value = (afterWrite ? '提示词已写入，但刷新失败，请刷新核对：' : '') + apiErrorText(error)
    }
  )
}

// 通用提示词版本库懒加载：与提示词文件并行拉取，失败不阻断卡片（一键写入区就地提示）
const loadPromptVersions = () =>
  versionReads.run(
    () => settingsApi.getSettings(),
    settings => {
      versionsError.value = ''
      const prompts = settings.prompts
      promptEntries.value = prompts?.entries ?? []
      // 默认选中当前生效版本；未指定生效版本时退化为第一个版本
      activeVersion.value = prompts?.activeVersion || ''
      selectedVersion.value = activeVersion.value || promptEntries.value[0]?.version || ''
    },
    error => {
      versionsError.value = '读取通用提示词版本失败：' + apiErrorText(error)
      promptEntries.value = []
      activeVersion.value = ''
    }
  )

const startEdit = () => {
  // 未加载完成或不可写时不进入编辑，避免把未知内容当作空草稿保存覆盖原文件
  if (busy.value || loadError.value || !info.value || !info.value.writable || info.value.readError) return
  draft.value = info.value.content
  originalDraft.value = draft.value
  editRevision.value = info.value.revision
  saveError.value = ''
  editing.value = true
}

const cancelEdit = () => {
  if (busy.value) return
  const discard = () => {
    editing.value = false
    saveError.value = ''
  }
  if (draft.value === originalDraft.value) discard()
  else askConfirm({ message: `放弃对 ${info.value?.path} 的修改？`, confirmText: '放弃修改', action: discard })
}

async function writePrompt(content: string, revision: string, activity: 'edit' | 'version') {
  if (busy.value) return
  activeWrite.value = activity
  const errorState = activity === 'edit' ? saveError : applyError
  errorState.value = ''
  try {
    await clientConfigApi.saveAgentPrompt(props.agent, content, revision)
    emit('saved')
    editing.value = false
    await load(true)
  } catch (error) {
    errorState.value = apiErrorText(error)
    if (error instanceof ApiError && error.committed) {
      editing.value = false
      loadError.value = '提示词已写入，请刷新核对。' + errorState.value
    }
  } finally {
    activeWrite.value = undefined
  }
}
const save = () => {
  if (editing.value) return writePrompt(draft.value, editRevision.value, 'edit')
}

const applyPromptVersion = () => {
  if (busy.value || editing.value || loadError.value || !info.value?.writable || info.value.readError) return
  const entry = promptEntries.value.find(item => item.version === selectedVersion.value)
  if (!entry) return
  const content = entry.content,
    revision = info.value.revision
  if (info.value?.exists && info.value.content) {
    askConfirm({
      message: `将用通用提示词「${entry.version}」整体替换 ${info.value.path}，原内容会自动保存 .bak 备份。继续？`,
      confirmText: '替换',
      action: () => writePromptEntry(content, revision)
    })
    return
  }
  void writePromptEntry(content, revision)
}

const writePromptEntry = (content: string, revision: string) => {
  if (editing.value || loadError.value || !info.value?.writable || info.value.readError) return
  return writePrompt(content, revision, 'version')
}

onMounted(() => {
  void load()
  void loadPromptVersions()
})
</script>

<style scoped>
@reference "@/styles/index.css";

.prompt-file-path {
  @apply flex items-baseline flex-wrap;
}

.prompt-file-path code {
  @apply [overflow-wrap:anywhere] [font-size:0.85rem];
}

.prompt-preview {
  @apply max-h-90 overflow-auto [padding:12px_14px] [background:color-mix(in_srgb,_var(--surface-variant)_45%,_transparent)] rounded-badge [font-size:0.85rem] [line-height:1.6] whitespace-pre-wrap [overflow-wrap:anywhere];
}

.prompt-editor :deep(textarea) {
  @apply [font-family:inherit] [line-height:1.6];
}

.prompt-version-select {
  @apply min-w-60;
}
</style>
