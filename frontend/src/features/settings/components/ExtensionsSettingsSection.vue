<template>
  <section aria-labelledby="extensions-settings-title">
    <div class="section-heading">
      <div>
        <h2 id="extensions-settings-title" class="text-lg font-bold">Skills</h2>
        <div class="text-sm text-muted-foreground mt-1">
          管理项目 Skills 目录及拓展备份。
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
        density="comfortable"
        autocomplete="off"
        spellcheck="false"
        class="mb-4"
      />

      <UiAlert v-if="extensionsNotice" :type="extensionsNotice.type" class="mt-4">
        {{ extensionsNotice.message }}
      </UiAlert>

      <SettingsSaveAction type="submit" :loading="saving" :disabled="!extensionsDirty">保存 Skills 设置</SettingsSaveAction>
    </UiForm>

    <div class="mt-6"><ExtensionTransfer :disabled="extensionsDirty || saving" /></div>
  </section>
</template>

<script setup lang="ts">
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import { ExtensionTransfer } from '@/features/extensions'
import type { useExtensionsSettings } from '@/features/settings/composables/useExtensionsSettings'

const props = defineProps<{ editor: ReturnType<typeof useExtensionsSettings> }>()
const {
  extensionsFormRef,
  skillsDir,
  extensionsDirty,
  extensionsNotice,
  saveExtensionsSettings,
  saving
} = props.editor
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
