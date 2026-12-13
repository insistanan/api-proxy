<template>
  <div class="skills-page">
    <div :class="!embedded && 'skills-header-sticky'">
      <PageHeader :compact="embedded" title="Skills" description="发现、安装并管理各客户端使用的技能。">
        <OfficialSkills :disabled="batchRunning || translationInProgress" @installed="refresh" />
        <ExtensionTransfer scope="skills" @restored="loadSkills" />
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
        <UiButton
          variant="outlined" size="small" prepend-icon="mdi-cloud-download-outline"
          :disabled="loading || batchRunning || translationInProgress" @click="updatesDialog = true">检查更新</UiButton>
        <UiButton variant="outlined" size="small" prepend-icon="mdi-sync" :loading="syncing" @click="syncManifest">同步到 Agent</UiButton>
        <UiButton
          variant="outlined" size="small" prepend-icon="mdi-archive-outline" :loading="consolidating"
          :disabled="batchRunning || translationInProgress" @click="consolidateInstalledSkills">立即收集本机 Skills</UiButton>
        <UiButton variant="outlined" size="small" prepend-icon="mdi-swap-horizontal" @click="displayLanguage = displayLanguage === 'zh' ? 'en' : 'zh'">
          {{ displayLanguage === 'zh' ? '切换为英文显示' : '切换为中文显示' }}
        </UiButton>
        <UiButton
          variant="outlined" size="small" prepend-icon="mdi-translate"
          :disabled="loading || translationInProgress || batchRunning || batchStarting || !batchTargets.length" @click="openBatchTranslation()">批量翻译项目技能</UiButton>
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
    <UiAlert v-if="error" type="error" class="mb-5" closable @click:close="error = ''">{{
      error
    }}</UiAlert>

    <SkillUpdatesDialog v-model="updatesDialog" @updated="loadSkills" />
    <SkillsFilterBar>
      <AISearchPanel :key="catalog.searchSession.value" v-model:selected-ids="aiSelectedIds" scope="Skills" :items="aiItems" :searcher="aiApi.search" />
    </SkillsFilterBar>
    <SkillsLocationsPanel />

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

    <ConfirmDialog
      v-model="deleteDialog"
      :title="deleteSource ? '删除 Skill' : '批量删除 Skill'"
      :message="deleteSource
        ? `确认删除「${deleteSource.name}」吗？将移除 ${deleteSource.path} 下的整个 Skill 目录。`
        : `确认删除选中的 ${selectedCount} 个 Skill 吗？将移除其在各 Agent 目录与项目目录中的全部副本（只读来源除外）。`"
      :confirm-text="deleteSource ? '删除' : '全部删除'"
      :loading="deleting"
      @confirm="deleteSkills"
    />
  </div>
</template>

<script setup lang="ts">
import { ExtensionTransfer } from '@/features/extensions'
import OfficialSkills from '../components/OfficialSkills.vue'
import { computed, ref } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import AISearchPanel from '@/shared/components/ai/AISearchPanel.vue'
import { aiApi } from '@/api/ai'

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
  aiSelectedIds,
  loadSkills,
  syncManifest,
  consolidateInstalledSkills,
  openImport,
  deleteDialog,
  deleteSource,
  deleting,
  selectedCount,
  deleteSkills
} = catalog
const { openDiscover } = discovery
const { openBatchTranslation, batchTargets, batchResultDialog } = batch
const updatesDialog = ref(false)
const aiItems = computed(() => catalog.skills.value.map(skill => ({
  id: `${skill.locationKey}:${skill.name}`,
  title: skill.displayName || skill.name,
  content: [skill.description, skill.translatedDescription, skill.note].filter(Boolean).join('\n'),
  tags: [skill.agent, skill.sourceType, skill.repository].filter((value): value is string => !!value),
  group: skill.group,
  category: skill.agent
})))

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
