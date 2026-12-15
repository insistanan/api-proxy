<template>
  <AppDialog
    v-model="importDialog"
    title="安装 Skill"
    description="上传 ZIP 压缩包或 SKILL.md，安装到项目 Skills 目录。"
    size="md"
    :busy="importing"
    :confirm="{ text: '安装', disabled: !importFile }"
    @confirm="importSelected"
  >
    <UiFileInput
      v-model="importFile"
      :disabled="importing"
      accept=".zip,.md,text/markdown,application/zip"
      label="ZIP 压缩包或 SKILL.md"
    />
    <UiSelect
      v-model="importTargets"
      :disabled="importing"
      :items="extraInstallLocations"
      item-title="agent"
      item-value="key"
      label="同时安装到（可选）"
      multiple
    />
    <p v-if="importFile" class="my-3 break-all text-sm">
      {{ importFile.name }} → 项目 Skills{{
        importTargets.length
          ? '、' +
            extraInstallLocations
              .filter(item => importTargets.includes(item.key))
              .map(item => item.agent)
              .join('、')
          : ''
      }}
    </p>
    <UiAlert type="warning"
      >安装会整目录替换同名 Skill，并更新已勾选的客户端副本。ZIP 须包含唯一主 Skill 的有效
      <code>SKILL.md</code>，其目录内可包含子 Skill 和配套资源。</UiAlert
    >
  </AppDialog>
</template>

<script setup lang="ts">
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiFileInput from '@/shared/ui/field/FileInput.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog } = useSkillsPage()
const { importDialog, importFile, importTargets, importing, importSelected, extraInstallLocations } = catalog
</script>
