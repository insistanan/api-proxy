<template>
  <AppDialog
    v-model="remotePreviewDialog"
    :title="`安装 ${remotePreview?.name || ''}`"
    :description="remotePreview?.source"
    size="lg"
    :busy="remoteInstalling"
  >
    <UiAlert v-if="remoteError" type="error" variant="tonal" class="mb-4">{{ remoteError }}</UiAlert>
    <div v-if="remotePreview" class="text-sm mb-4">{{ remotePreview.description }}</div>
    <div v-if="remotePreview" class="flex flex-wrap gap-2 mb-4">
      <UiBadge size="small" label>{{ remotePreview.files.length }} 个文件</UiBadge>
      <UiBadge v-if="remotePreview.license" size="small" label>许可证：{{ remotePreview.license }}</UiBadge>
      <UiBadge v-if="remotePreview.commit" size="small" label :title="remotePreview.commit"
        >提交 {{ remotePreview.commit.slice(0, 7) }}</UiBadge
      >
      <UiBadge v-if="remotePreview.containsScripts" size="small" color="warning" label
        >包含 scripts/，请先审阅</UiBadge
      >
      <UiButton
        v-if="remotePreview.repositoryUrl"
        :href="remotePreview.repositoryUrl"
        target="_blank"
        rel="noreferrer"
        size="small"
        variant="text"
        prepend-icon="mdi-open-in-new"
        >GitHub 仓库</UiButton
      >
    </div>
    <UiSelect
      v-model="remoteTargets"
      :items="writableLocations"
      item-title="agent"
      item-value="key"
      label="安装目标"
      variant="outlined"
      multiple
      chips
      :disabled="remoteInstalling"
    />
    <UiSelect
      v-model="remoteGroup"
      :items="existingGroupOptions"
      item-title="title"
      item-value="value"
      label="分组（可选，可输入新建）"
      variant="outlined"
      searchable
      creatable
      clearable
      class="mt-4"
      :disabled="remoteInstalling"
    />
    <UiAlert type="warning" density="compact" variant="tonal" class="mb-4"
      >安装当前预览的版本，并更新已启用的托管副本。同名 Skill 会整体替换现有目录（含未托管副本和本地修改）；预览过期后需重新预览。远程脚本仅保存为文件。</UiAlert
    >
    <div v-if="remotePreview" class="file-list">
      <div class="text-xs text-muted-foreground mb-2">将安装的文件</div>
      <div v-for="file in remotePreview.files" :key="file.path" class="flex justify-between text-sm">
        <code>{{ file.path }}</code
        ><span class="text-muted-foreground">{{ formatBytes(file.size) }}</span>
      </div>
    </div>
    <template #actions>
      <UiButton variant="text" :disabled="remoteInstalling" @click="remotePreviewDialog = false">取消</UiButton>
      <UiButton
        color="primary"
        :disabled="!remotePreview || remoteTargets.length === 0"
        :loading="remoteInstalling"
        @click="installRemote"
        >安装</UiButton
      >
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { formatBytes } from '@/features/extensions/skills/composables/skillDiscovery'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { discovery, catalog } = useSkillsPage()
const { remotePreviewDialog, remotePreview, remoteTargets, remoteGroup, remoteError, remoteInstalling, installRemote } =
  discovery
const { writableLocations, groupOptions } = catalog
// 只列已有分组，「全部分组」是筛选专用项；新建组名通过 creatable 直接输入
const existingGroupOptions = computed(() => groupOptions.value.filter(option => option.value !== ''))
</script>

<style scoped>
@reference "@/styles/index.css";

.file-list {
  @apply max-h-55 overflow-y-auto [border:1px_solid_color-mix(in_srgb,_var(--foreground)_12%,_transparent)] rounded-badge p-3;
}
</style>
