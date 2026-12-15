<template>
  <AppDialog
    v-model="discoverDialog"
    title="发现 Skill"
    description="从 skills.sh 搜索并安装到本机，安装前会从 GitHub 校验 SKILL.md 和文件清单。"
    size="xl"
    :busy="remoteSearching"
  >
    <UiInput
      :model-value="discoverQuery"
      label="搜索 Skill，例如 ui、testing、react"
      hide-details="auto"
      clearable
      @update:model-value="discoverQuery = $event ?? ''"
      @keyup.enter="searchRemote"
    >
      <template #append-inner
        ><UiButton
          icon="mdi-magnify"
          aria-label="搜索远程 Skill"
          variant="text"
          size="small"
          :loading="remoteSearching"
          @click="searchRemote"
      /></template>
    </UiInput>
    <UiAlert v-if="discoverError" type="error" class="mt-4">{{ discoverError }}</UiAlert>
    <UiProgress v-if="remoteSearching" indeterminate color="primary" class="mt-4" />
    <EmptyState
      v-if="!remoteSearching && remoteResults.length === 0 && remoteSearched"
      variant="inline"
      icon="mdi-magnify-close"
      title="没有找到匹配的 Skill"
      description="换个关键词再搜一次，例如 ui、testing、react。"
    />
    <p v-if="remoteSearched && !remoteSearching" role="status" class="mt-2 text-sm text-muted-foreground">
      检索到 {{ remoteResults.length }} 项
    </p>
    <UiTable v-if="remoteResults.length" class="mt-4 remote-results-table">
      <thead>
        <tr>
          <th>Skill</th>
          <th>来源</th>
          <th>安装量</th>
          <th class="text-right">操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="result in remoteResults" :key="result.id">
          <td>
            <div class="font-medium">{{ result.name || result.skillId }}</div>
            <div class="text-xs text-muted-foreground">{{ result.skillId }}</div>
          </td>
          <td>
            <a
              v-if="result.repositoryUrl"
              :href="result.repositoryUrl"
              target="_blank"
              rel="noreferrer"
              class="source-link"
              >{{ result.source }}</a
            ><span v-else>{{ result.source }}</span>
          </td>
          <td class="install-count-cell">
            <span class="install-count">{{ formatInstalls(result.installs) }}</span>
          </td>
          <td class="text-right">
            <UiButton
              size="small"
              variant="tonal"
              color="primary"
              :loading="remoteInspectingId === result.id"
              @click="inspectRemote(result.id)"
              >查看并安装</UiButton
            >
          </td>
        </tr>
      </tbody>
    </UiTable>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { formatInstalls } from '@/features/extensions/skills/composables/skillDiscovery'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { discovery } = useSkillsPage()
const {
  discoverDialog,
  discoverQuery,
  discoverError,
  remoteResults,
  remoteSearched,
  remoteSearching,
  remoteInspectingId,
  searchRemote,
  inspectRemote
} = discovery
</script>

<style scoped>
@reference "@/styles/index.css";

.remote-results-table {
  @apply [border:1px_solid_color-mix(in_srgb,_var(--foreground)_12%,_transparent)];
}
.install-count-cell,
.install-count {
  @apply min-w-21 whitespace-nowrap;
}
.source-link {
  @apply text-primary no-underline;
}
.source-link:hover {
  @apply underline;
}
</style>
