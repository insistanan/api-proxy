<template>
  <section aria-labelledby="extensions-settings-title">
    <div class="section-heading">
      <div>
        <h2 id="extensions-settings-title" class="text-lg font-bold">Skills</h2>
        <div class="text-sm text-muted-foreground mt-1">
          此目录用于全局存放 Skills。安装、启用和分发由各项技能单独管理。
        </div>
      </div>
      <UiButton to="/skills" target="_blank" rel="noopener" variant="outlined" size="small"
        >管理 Skills（新标签页）</UiButton
      >
    </div>

    <UiForm ref="extensionsFormRef" @submit.prevent="saveExtensionsSettings">
      <UiInput
        v-model="skillsDir"
        label="项目 Skills 目录路径"
        placeholder="D:\data\agent-skills"
        hint="填写绝对路径，留空使用工作区下的 skills/；修改后原目录会自动迁移到新位置。"
        persistent-hint
        prepend-inner-icon="mdi-folder-open"
        density="comfortable"
        autocomplete="off"
        spellcheck="false"
        class="mb-4"
      />

      <UiAlert v-if="extensionsNotice" :type="extensionsNotice.type" class="mt-4">
        {{ extensionsNotice.message }}
      </UiAlert>

      <SettingsSaveAction type="submit" :loading="saving" :disabled="!extensionsDirty"
        >保存 Skills 设置</SettingsSaveAction
      >
    </UiForm>

    <p v-if="extensionsDirty" class="mt-6 text-sm text-warning">请先保存目录修改，再导入或导出扩展。</p>
    <div class="mt-6"><ExtensionTransfer :disabled="extensionsDirty || saving" /></div>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import { ExtensionTransfer } from '@/features/extensions'
import type { useExtensionsSettings } from '@/features/settings/composables/useExtensionsSettings'

const props = defineProps<{ editor: ReturnType<typeof useExtensionsSettings> }>()
const { extensionsFormRef, skillsDir, extensionsDirty, extensionsNotice, saveExtensionsSettings, saving } = props.editor
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
