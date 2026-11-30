<template>
  <div class="skills-page">
    <div class="skills-header-sticky">
      <PageHeader title="Skills" description="发现、安装并管理各客户端使用的技能。">
        <UiButton variant="text" prepend-icon="mdi-refresh" :loading="loading" @click="loadSkills">刷新</UiButton>
        <UiButton
          variant="tonal"
          prepend-icon="mdi-cloud-download-outline"
          :disabled="loading || batchRunning || translationInProgress"
          @click="updatesDialog = true"
        >检查更新</UiButton>
        <UiButton variant="text" prepend-icon="mdi-sync" :loading="syncing" @click="syncManifest"
          >同步到 Agent</UiButton
        >
        <UiButton
          variant="text"
          prepend-icon="mdi-source-branch"
          :disabled="batchRunning || translationInProgress"
          @click="gitDialog = true"
          >仓库同步</UiButton
        >
        <UiButton
          variant="text"
          prepend-icon="mdi-archive-outline"
          :loading="consolidating"
          :disabled="batchRunning || translationInProgress"
          @click="consolidateInstalledSkills"
          >导入现有</UiButton
        >
        <UiButton
          variant="text"
          prepend-icon="mdi-swap-horizontal"
          @click="displayLanguage = displayLanguage === 'zh' ? 'en' : 'zh'"
          >{{ displayLanguage === 'zh' ? '显示英文' : '显示中文' }}</UiButton
        >
        <UiButton
          variant="text"
          prepend-icon="mdi-translate"
          :disabled="loading || translationInProgress || batchRunning || batchStarting || !batchTargets.length"
          @click="openBatchTranslation()"
          >批量翻译项目技能</UiButton
        >
        <UiButton
          variant="tonal"
          prepend-icon="mdi-magnify"
          :disabled="batchRunning || translationInProgress"
          @click="openDiscover"
          >发现 Skill</UiButton
        >
        <UiButton
          color="primary"
          prepend-icon="mdi-plus"
          :disabled="batchRunning || translationInProgress"
          @click="openImport"
          >本地安装</UiButton
        >
      </PageHeader>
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

    <ExtensionsGitDialog v-model="gitDialog" @updated="loadSkills" />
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
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import ExtensionsGitDialog from '@/features/extensions/components/ExtensionsGitDialog.vue'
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

const { catalog, batch, discovery } = provideSkillsPage()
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
const gitDialog = ref(false)
const updatesDialog = ref(false)
</script>

<style scoped>
@reference "@/styles/index.css";

.skills-page {
  @apply max-w-360 [margin:0_auto];
}
.skills-header-sticky {
  @apply sticky [top:var(--app-header-height,_0px)] [z-index:4] bg-background [box-shadow:0_-32px_0_0_var(--background)];
}
</style>
