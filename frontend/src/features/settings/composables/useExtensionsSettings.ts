import { computed, ref, type Ref } from 'vue'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import { settingsSaver, updateSettingsSection } from '@/features/settings/composables/reportSettingsSaveError'

export function useExtensionsSettings(saving: Ref<boolean>, reloadRequired: Ref<boolean>) {
  const extensionsFormRef = ref()
  const skillsDir = ref('')
  const savedSkillsDir = ref('')
  const extensionsNotice = ref<Notice>(null)

  const extensionsDirty = computed(() => skillsDir.value.trim() !== savedSkillsDir.value)

  function applySaved(dir: string) {
    savedSkillsDir.value = dir
    skillsDir.value = dir
  }

  const saveExtensionsSettings = settingsSaver(
    saving,
    reloadRequired,
    extensionsNotice
  )(async () => {
    const dirChanged = skillsDir.value.trim() !== savedSkillsDir.value
    const { valid } = await extensionsFormRef.value.validate()
    if (!valid) return
    const saved = await updateSettingsSection(
      'extensions',
      {
        skillsDir: skillsDir.value.trim()
      },
      '扩展'
    )
    applySaved(saved.skillsDir)
    extensionsNotice.value = {
      type: 'success',
      message: dirChanged ? '扩展目录已迁移并保存' : '拓展设置已保存'
    }
  })

  return { applySaved, extensionsFormRef, skillsDir, extensionsDirty, extensionsNotice, saveExtensionsSettings, saving }
}
