<template>
  <div class="skills-page">
    <div v-if="!embedded" class="skills-header-sticky">
      <PageHeader title="Skills" description="发现、安装并管理各客户端使用的技能。">
        <UiButton variant="outlined" size="small" prepend-icon="mdi-refresh" :loading="loading" @click="refresh">刷新</UiButton>
        <UiButton
          variant="tonal"
          size="small"
          prepend-icon="mdi-magnify"
          :disabled="batchRunning || translationInProgress"
          @click="openDiscover"
          >发现 Skill</UiButton
        >
        <UiButton
          color="primary"
          size="small"
          prepend-icon="mdi-plus"
          :disabled="batchRunning || translationInProgress"
          @click="openImport"
          >本地安装</UiButton
        >
        <UiMenu>
          <template #activator="{ props: menuProps }">
            <UiButton v-bind="menuProps" variant="outlined" size="small" prepend-icon="mdi-dots-vertical">更多操作</UiButton>
          </template>
          <UiList density="compact" class="w-52">
            <UiListItem :disabled="loading || batchRunning || translationInProgress" @click="updatesDialog = true">
              <template #prepend><UiIcon size="small">mdi-cloud-download-outline</UiIcon></template>
              <span>检查更新</span>
            </UiListItem>
            <UiListItem :disabled="syncing" @click="syncManifest">
              <template #prepend><UiIcon size="small">mdi-sync</UiIcon></template>
              <span>{{ syncing ? '同步中…' : '同步到 Agent' }}</span>
            </UiListItem>
            <UiListItem :disabled="consolidating || batchRunning || translationInProgress" @click="consolidateInstalledSkills">
              <template #prepend><UiIcon size="small">mdi-archive-outline</UiIcon></template>
              <span>{{ consolidating ? '收集中…' : '立即收集本机 Skills' }}</span>
            </UiListItem>
            <hr class="my-1 border-0 border-t border-border" />
            <UiListItem @click="displayLanguage = displayLanguage === 'zh' ? 'en' : 'zh'">
              <template #prepend><UiIcon size="small">mdi-swap-horizontal</UiIcon></template>
              <span>{{ displayLanguage === 'zh' ? '切换为英文显示' : '切换为中文显示' }}</span>
            </UiListItem>
            <UiListItem :disabled="loading || translationInProgress || batchRunning || batchStarting || !batchTargets.length" @click="openBatchTranslation()">
              <template #prepend><UiIcon size="small">mdi-translate</UiIcon></template>
              <span>批量翻译项目技能</span>
            </UiListItem>
          </UiList>
        </UiMenu>
      </PageHeader>
    </div>
    <div v-else class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <p class="m-0 text-xs text-muted-foreground">发现、安装并管理各客户端使用的技能。</p>
      <div class="flex flex-wrap items-center gap-2">
        <UiButton variant="outlined" size="small" prepend-icon="mdi-refresh" :loading="loading" @click="refresh">刷新</UiButton>
        <UiButton
          variant="tonal"
          size="small"
          prepend-icon="mdi-magnify"
          :disabled="batchRunning || translationInProgress"
          @click="openDiscover"
          >发现 Skill</UiButton
        >
        <UiButton
          color="primary"
          size="small"
          prepend-icon="mdi-plus"
          :disabled="batchRunning || translationInProgress"
          @click="openImport"
          >本地安装</UiButton
        >
        <UiMenu>
          <template #activator="{ props: menuProps }">
            <UiButton v-bind="menuProps" variant="outlined" size="small" prepend-icon="mdi-dots-vertical">更多操作</UiButton>
          </template>
          <UiList density="compact" class="w-52">
            <UiListItem :disabled="loading || batchRunning || translationInProgress" @click="updatesDialog = true">
              <template #prepend><UiIcon size="small">mdi-cloud-download-outline</UiIcon></template>
              <span>检查更新</span>
            </UiListItem>
            <UiListItem :disabled="syncing" @click="syncManifest">
              <template #prepend><UiIcon size="small">mdi-sync</UiIcon></template>
              <span>{{ syncing ? '同步中…' : '同步到 Agent' }}</span>
            </UiListItem>
            <UiListItem :disabled="consolidating || batchRunning || translationInProgress" @click="consolidateInstalledSkills">
              <template #prepend><UiIcon size="small">mdi-archive-outline</UiIcon></template>
              <span>{{ consolidating ? '收集中…' : '立即收集本机 Skills' }}</span>
            </UiListItem>
            <hr class="my-1 border-0 border-t border-border" />
            <UiListItem @click="displayLanguage = displayLanguage === 'zh' ? 'en' : 'zh'">
              <template #prepend><UiIcon size="small">mdi-swap-horizontal</UiIcon></template>
              <span>{{ displayLanguage === 'zh' ? '切换为英文显示' : '切换为中文显示' }}</span>
            </UiListItem>
            <UiListItem :disabled="loading || translationInProgress || batchRunning || batchStarting || !batchTargets.length" @click="openBatchTranslation()">
              <template #prepend><UiIcon size="small">mdi-translate</UiIcon></template>
              <span>批量翻译项目技能</span>
            </UiListItem>
          </UiList>
        </UiMenu>
      </div>
    </div>

    <div v-if="batchRunning || batchResult" class="mb-4 flex items-center gap-3 text-sm text-muted-foreground">
      <span role="status">{{ batchRunning ? batchProgress : batchResultLabel }}</span>
      <UiButton v-if="batchRunning" variant="text" size="small" @click="cancelSkillTranslation">取消翻译</UiButton>
      <UiButton v-if="!batchRunning && batchResult" variant="text" size="small" @click="batchResultDialog = true"
        >查看翻译结果</UiButton
      >
    </div>

    <UiAlert v-if="batchStatusError" type="warning" class="mb-4">读取翻译任务状态失败。{{ batchStatusError }}</UiAlert>
    <UiAlert v-if="error" type="error" variant="tonal" class="mb-5" closable @click:close="error = ''">{{
      error
    }}</UiAlert>

    <SkillUpdatesDialog v-model="updatesDialog" @updated="loadSkills" />
    <SkillsLocationsPanel />
    <SkillsFilterBar />

    <UiProgress v-if="loading" indeterminate color="primary" class="mb-4" />

    <SkillsTable />

    <SkillImportDialog />
    <SkillDiscoverDialog />
    <SkillRemotePreviewDialog />
    <SkillBatchTranslationDialog />
    <SkillBatchResultDialog />
    <SkillDetailDialog />
    <SkillCopyDialog />
    <SkillGroupDialog />
    <SkillBatchCopyDialog />

    <ConfirmDialog
      v-model="deleteDialog"
      title="删除 Skill"
      :message="`确认删除「${selectedSkill?.name || ''}」吗？将移除 ${selectedSkill?.path || ''} 下的整个 Skill 目录。`"
      confirm-text="删除"
      :loading="deleting"
      @confirm="deleteSelected"
    />
    <ConfirmDialog
      v-model="batchDeleteDialog"
      title="批量删除 Skill"
      :message="`确认删除选中的 ${selectedCount} 个 Skill 吗？将移除其在各 Agent 目录与项目目录中的全部副本（只读来源除外）。`"
      confirm-text="全部删除"
      :loading="batchDeleting"
      @confirm="deleteBatchSkills"
    />
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiList from '@/shared/ui/navigation/List.vue'
import UiListItem from '@/shared/ui/navigation/ListItem.vue'
import UiMenu from '@/shared/ui/overlay/Menu.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'

defineProps<{ embedded?: boolean }>()
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import SkillUpdatesDialog from '@/features/extensions/skills/components/SkillUpdatesDialog.vue'
import SkillsLocationsPanel from '@/features/extensions/skills/components/SkillsLocationsPanel.vue'
import SkillsFilterBar from '@/features/extensions/skills/components/SkillsFilterBar.vue'
import SkillsTable from '@/features/extensions/skills/components/SkillsTable.vue'
import SkillImportDialog from '@/features/extensions/skills/components/SkillImportDialog.vue'
import SkillDiscoverDialog from '@/features/extensions/skills/components/SkillDiscoverDialog.vue'
import SkillRemotePreviewDialog from '@/features/extensions/skills/components/SkillRemotePreviewDialog.vue'
import SkillBatchTranslationDialog from '@/features/extensions/skills/components/SkillBatchTranslationDialog.vue'
import SkillBatchResultDialog from '@/features/extensions/skills/components/SkillBatchResultDialog.vue'
import SkillDetailDialog from '@/features/extensions/skills/components/SkillDetailDialog.vue'
import SkillCopyDialog from '@/features/extensions/skills/components/SkillCopyDialog.vue'
import SkillGroupDialog from '@/features/extensions/skills/components/SkillGroupDialog.vue'
import SkillBatchCopyDialog from '@/features/extensions/skills/components/SkillBatchCopyDialog.vue'
import {
  batchProgress,
  batchResult,
  batchResultLabel,
  batchRunning,
  batchStarting,
  batchStatusError,
  cancelSkillTranslation,
  translationInProgress
} from '@/features/extensions/skills/composables/translationBatch'
import { provideSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog, batch, discovery, refresh } = provideSkillsPage()
const {
  loading,
  error,
  syncing,
  consolidating,
  displayLanguage,
  loadSkills,
  syncManifest,
  consolidateInstalledSkills,
  openImport,
  deleteDialog,
  selectedSkill,
  deleting,
  deleteSelected,
  batchDeleteDialog,
  batchDeleting,
  selectedCount,
  deleteBatchSkills
} = catalog
const { openDiscover } = discovery
const { openBatchTranslation, batchTargets, batchResultDialog } = batch
const updatesDialog = ref(false)
</script>

<style scoped>
@reference "@/styles/index.css";

.skills-page {
  @apply w-full;
}
.skills-header-sticky {
  @apply relative min-w-0;
}
</style>
