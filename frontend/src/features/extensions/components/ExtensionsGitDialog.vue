<template>
  <AppDialog v-model="open" title="仓库变更与导出范围" size="lg">
    <SkillsGitChanges :status="status" />
    <p class="mt-4 text-xs leading-relaxed text-muted-foreground">
      如本地和远程都有新提交，请先在仓库目录提交本地改动，再用
      <code>git fetch origin</code> 和 <code>git merge '@{upstream}'</code> 合并。解决冲突后再推送。
      领先和落后显示的是最近一次获取的远程引用。
    </p>
  </AppDialog>
</template>

<script setup lang="ts">
import type { ExtensionsGitStatus } from '@/types'
import SkillsGitChanges from '@/features/extensions/components/SkillsGitChanges.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'

defineProps<{ status: ExtensionsGitStatus }>()
const open = defineModel<boolean>({ default: false })
</script>
