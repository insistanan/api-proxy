<template>
  <AppDialog
    v-model="importDialog"
    title="安装 Skill"
    description="上传 ZIP 压缩包或 SKILL.md，选择要写入的 Agent 目录。"
    size="md"
    :busy="importing"
  >
    <UiFileInput
      v-model="importFile"
      accept=".zip,.md,text/markdown,application/zip"
      label="ZIP 压缩包或 SKILL.md"
      variant="outlined"
      prepend-icon="mdi-paperclip"
      show-size
    />
    <UiSelect
      v-model="importTargets"
      :items="writableLocations"
      item-title="agent"
      item-value="key"
      label="安装目标"
      variant="outlined"
      multiple
      chips
    />
    <UiAlert type="warning" density="compact" variant="tonal"
      >项目目录会保留一份来源，并更新已启用的托管副本。同名目录未托管或已在本地修改时会报告冲突；ZIP
      必须包含单一、有效的 <code>SKILL.md</code>。</UiAlert
    >
    <template #actions>
      <UiButton variant="text" :disabled="importing" @click="importDialog = false">取消</UiButton>
      <UiButton
        color="primary"
        :disabled="!importFile || importTargets.length === 0"
        :loading="importing"
        @click="importSelected"
        >安装</UiButton
      >
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiFileInput from '@/shared/ui/field/FileInput.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { importDialog, importFile, importTargets, importing, importSelected, writableLocations } = catalog
</script>
