<template>
  <div class="space-y-2 text-sm">
    <p class="text-muted-foreground">{{ status.changeGroups?.length ? '本地未提交变更' : '没有未提交的变更' }}</p>
    <details v-for="group in status.changeGroups" :key="group.skill || '_repository'" class="rounded-md border border-border p-2">
      <summary class="cursor-pointer">
        {{ group.skill || '清单与其他仓库文件' }} · {{ summarize(group.files) }}
      </summary>
      <ul class="my-1 ml-5 list-disc break-all">
        <li v-for="file in group.files" :key="file.path">{{ labels[file.kind] }} · {{ file.path }}</li>
      </ul>
    </details>
    <UiAlert v-if="status.exportError" type="error">{{ status.exportError }}</UiAlert>
    <details v-else-if="status.exportRevision">
      <summary class="cursor-pointer">查看完整导出范围与排除项</summary>
      <p class="my-1 text-muted-foreground">包括 Skill 资源、启用清单和仓库根目录的 mcp.json。列表也包含未改动的文件。</p>
      <ul class="ml-5 list-disc break-all"><li v-for="path in status.exportFiles" :key="path">{{ path }}</li></ul>
      <p v-if="status.exportExcluded?.length" class="mt-2 text-muted-foreground">保留在本机：</p>
      <ul class="ml-5 list-disc break-all">
        <li v-for="item in status.exportExcluded" :key="item.path">{{ item.path }}：{{ item.reason }}</li>
      </ul>
    </details>
  </div>
</template>

<script setup lang="ts">
import type { ExtensionsGitStatus } from '@/types'
import UiAlert from '@/shared/ui/feedback/Alert.vue'

defineProps<{ status: ExtensionsGitStatus }>()

const labels = { added: '新增', modified: '修改', deleted: '删除', conflict: '冲突' }
type Kind = keyof typeof labels
function summarize(files: Array<{ kind: Kind }>) {
  const counts = { added: 0, modified: 0, deleted: 0, conflict: 0 }
  for (const file of files) counts[file.kind]++
  return (Object.keys(labels) as Kind[]).filter(kind => counts[kind]).map(kind => `${labels[kind]} ${counts[kind]}`).join('，')
}
</script>
