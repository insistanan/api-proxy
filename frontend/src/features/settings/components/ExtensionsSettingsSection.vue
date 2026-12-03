<template>
  <section aria-labelledby="extensions-settings-title">
    <div class="section-heading">
      <div>
        <h2 id="extensions-settings-title" class="text-lg font-bold">Skills</h2>
        <div class="text-sm text-muted-foreground mt-1">
          管理项目 Skills 目录与它的 Git 仓库。
        </div>
      </div>
    </div>

    <UiForm ref="extensionsFormRef" @submit.prevent="saveExtensionsSettings">
      <UiInput
        v-model="skillsDir"
        label="项目 Skills 目录路径"
        placeholder="D:\data\agent-skills"
        hint="填写绝对路径，留空使用工作区下的 skills/；修改后原目录会自动迁移到新位置。"
        persistent-hint
        prepend-inner-icon="mdi-folder-open"
        variant="outlined"
        density="comfortable"
        autocomplete="off"
        spellcheck="false"
        class="mb-4"
      />

      <UiInput
        v-model="skillsRepoUrl"
        label="Git 远程仓库地址（可选）"
        placeholder="git@github.com:yourname/agent-extensions.git 或 https://..."
        hint="支持 HTTPS、SSH、file:// 或 Git 的 SCP 格式。"
        persistent-hint
        prepend-inner-icon="mdi-link-variant"
        variant="outlined"
        density="comfortable"
        autocomplete="off"
        spellcheck="false"
        :rules="[skillsRepoUrlRule]"
      />

      <UiAlert v-if="extensionsNotice" :type="extensionsNotice.type" variant="tonal" density="compact" class="mt-4">
        {{ extensionsNotice.message }}
      </UiAlert>

      <div class="settings-actions">
        <UiButton
          type="submit"
          color="primary"
          prepend-icon="mdi-content-save"
          :loading="saving"
          :disabled="!extensionsDirty"
        >
          保存 Skills 设置
        </UiButton>
      </div>
    </UiForm>

    <section class="mt-7 overflow-hidden rounded-lg border border-border" aria-labelledby="skills-git-title">
      <header class="flex flex-wrap items-center justify-between gap-3 border-b border-border px-4 py-3 sm:px-5">
        <div>
          <h3 id="skills-git-title" class="font-semibold">Skills 仓库</h3>
          <p class="mt-1 text-xs text-muted-foreground">同步 Skills、启用清单和仓库内的 mcp.json。</p>
        </div>
        <UiButton
          variant="text"
          size="small"
          prepend-icon="mdi-refresh"
          :loading="gitStatusLoading"
          :disabled="gitActionLoading !== null"
          @click="loadGitStatus"
        >
          刷新本地状态
        </UiButton>
      </header>

      <div class="space-y-4 px-4 py-4 sm:px-5">
        <UiAlert v-if="extensionsDirty" type="info" variant="tonal" density="compact">
          有未保存的设置。请先保存，再操作仓库。
        </UiAlert>
        <UiAlert v-if="gitStatusError" type="error" variant="tonal" density="compact">
          {{ gitStatusError }}
        </UiAlert>
        <p v-if="gitStatusLoading && !gitStatus" role="status" class="text-sm text-muted-foreground">正在读取仓库状态…</p>

        <template v-if="gitStatus">
          <div class="flex flex-wrap items-center gap-2">
            <UiBadge
              size="small"
              label
              :color="!gitStatus.gitAvailable ? 'error' : gitStatus.isGitRepo ? 'success' : 'warning'"
            >
              {{ !gitStatus.gitAvailable ? '未检测到 Git' : gitStatus.isGitRepo ? '已初始化' : '未初始化' }}
            </UiBadge>
            <UiBadge v-if="gitStatus.branch" size="small" label prepend-icon="mdi-source-branch">{{ gitStatus.branch }}</UiBadge>
            <UiBadge v-if="gitStatus.dirty" size="small" color="warning" label>{{ gitStatus.changeGroups?.length || 0 }} 组未提交变更</UiBadge>
            <UiBadge v-if="gitStatus.ahead > 0" size="small" color="info" label>本地领先 {{ gitStatus.ahead }}</UiBadge>
            <UiBadge v-if="gitStatus.behind > 0" size="small" color="warning" label>本地落后 {{ gitStatus.behind }}</UiBadge>
          </div>

          <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-2 text-sm">
            <dt class="text-muted-foreground">本地目录</dt>
            <dd class="min-w-0 break-all"><code>{{ gitStatus.skillsDir }}</code></dd>
            <dt class="text-muted-foreground">远程仓库</dt>
            <dd class="min-w-0 break-all"><code>{{ gitStatus.remoteUrl || savedSkillsRepoUrl || '未配置' }}</code></dd>
          </dl>

          <UiAlert v-if="gitStatus.exportError" type="error" variant="tonal" density="compact">
            <span class="font-medium">无法推送：</span>{{ gitStatus.exportError }}
          </UiAlert>
          <UiAlert v-if="gitStatus.migration && gitStatus.migration.stage !== 'complete'" type="warning" variant="tonal" density="compact">
            目录迁移阶段：{{ gitStatus.migration.stage }}。目标：{{ gitStatus.migration.target }}；来源：{{ gitStatus.migration.source }}；记录：{{ gitStatus.migration.recordPath }}
          </UiAlert>

          <div class="flex flex-wrap items-end justify-between gap-3 border-t border-border pt-4">
            <UiInput
              v-if="gitStatus.isGitRepo"
              v-model="commitMessage"
              label="提交说明（可选）"
              placeholder="同步 Skills"
              variant="outlined"
              density="compact"
              hide-details
              class="w-full sm:max-w-xs"
            />
            <div class="flex flex-wrap items-center gap-2">
              <template v-if="gitStatus.isGitRepo">
                <UiButton
                  variant="text"
                  size="small"
                  @click="showGitDetails = true"
                >变更与导出范围</UiButton>
                <UiButton
                  variant="tonal"
                  prepend-icon="mdi-cloud-download-outline"
                  :loading="gitActionLoading === 'pull'"
                  :disabled="gitBlocked || gitStatus.dirty || (!gitStatus.remoteUrl && !savedSkillsRepoUrl)"
                  @click="pullGitRepo"
                >拉取并分发</UiButton>
                <UiButton
                  color="primary"
                  prepend-icon="mdi-cloud-upload-outline"
                  :loading="gitActionLoading === 'push'"
                  :disabled="gitBlocked || !gitStatus.exportRevision || (!gitStatus.remoteUrl && !savedSkillsRepoUrl)"
                  @click="pushGitRepo"
                >提交并推送</UiButton>
              </template>
              <template v-else>
                <UiButton
                  variant="tonal"
                  prepend-icon="mdi-source-branch"
                  :loading="gitActionLoading === 'init'"
                  :disabled="gitBlocked"
                  @click="initGitRepo"
                >初始化仓库</UiButton>
                <UiButton
                  color="primary"
                  prepend-icon="mdi-cloud-download-outline"
                  :loading="gitActionLoading === 'clone'"
                  :disabled="gitBlocked || !savedSkillsRepoUrl"
                  @click="cloneGitRepo"
                >从远程克隆</UiButton>
              </template>
            </div>
          </div>
          <p v-if="gitStatus.dirty" class="text-xs text-muted-foreground">有未提交的改动时不能快进拉取。可在「变更与导出范围」查看详情。</p>
          <ExtensionsGitDialog v-if="gitStatus.isGitRepo" v-model="showGitDetails" :status="gitStatus" />
        </template>

        <UiAlert v-if="gitNotice" :type="gitNotice.type" variant="tonal" density="compact" class="whitespace-pre-line">
          {{ gitNotice.message }}
        </UiAlert>
      </div>
    </section>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import ExtensionsGitDialog from '@/features/extensions/components/ExtensionsGitDialog.vue'
import type { useExtensionsSettings } from '@/features/settings/composables/useExtensionsSettings'

const props = defineProps<{ editor: ReturnType<typeof useExtensionsSettings> }>()
const {
  extensionsFormRef,
  skillsDir,
  skillsRepoUrl,
  savedSkillsRepoUrl,
  extensionsDirty,
  extensionsNotice,
  skillsRepoUrlRule,
  saveExtensionsSettings,
  gitStatus,
  gitStatusLoading,
  gitStatusError,
  gitActionLoading,
  gitNotice,
  commitMessage,
  loadGitStatus,
  initGitRepo,
  cloneGitRepo,
  pullGitRepo,
  pushGitRepo,
  saving
} = props.editor
const showGitDetails = ref(false)
const gitBlocked = computed(() =>
  !gitStatus.value?.gitAvailable || extensionsDirty.value || saving.value ||
  gitStatusLoading.value || !!gitStatusError.value || gitActionLoading.value !== null
)
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
