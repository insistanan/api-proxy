<template>
  <AppDialog v-model="detailDialog" :title="selectedDisplayName" :description="selectedSkill ? sourceName(selectedSkill.agent) : undefined" size="xl">
    <UiAlert v-if="detailError" type="error" variant="tonal" class="mb-4">{{ detailError }}</UiAlert>
    <UiAlert v-else type="info" variant="tonal" density="compact" class="mb-4">{{ translationRecommendation }}</UiAlert>
    <div class="mb-4 grid grid-cols-1 gap-3 md:grid-cols-3">
      <UiInput
        v-model="skillNote"
        label="全局备注"
        variant="outlined"
        clearable
        hide-details="auto"
        @keyup.enter="saveSkillNote"
        ><template #append-inner
          ><UiButton
            icon="mdi-content-save"
            title="保存备注"
            aria-label="保存备注"
            variant="text"
            size="small"
            :loading="savingNote"
            :disabled="savingNote"
            @click="saveSkillNote" /></template
      ></UiInput>
      <UiSelect
        v-model="translationChannel"
        :items="translationChannelOptions"
        item-title="title"
        item-value="value"
        label="翻译协议 / 渠道"
        variant="outlined"
        :disabled="translationInProgress || batchRunning"
      />
      <UiSelect
        v-model="translationModel"
        searchable
        creatable
        :items="translationModelOptions"
        item-title="title"
        item-value="value"
        label="翻译模型"
        variant="outlined"
        clearable
        :disabled="translationInProgress || batchRunning"
        :loading="translationModelsLoading"
        :error-messages="!translationModel ? translationModelsError || undefined : undefined"
      />
    </div>
    <div class="grid grid-cols-12 gap-4">
      <div class="min-w-0 col-span-12 lg:col-span-6">
        <UiTextarea
          :model-value="originalContent"
          label="原 Skill（只读）"
          variant="outlined"
          rows="19"
          readonly
          no-resize
          class="skill-editor"
        />
      </div>
      <div class="min-w-0 col-span-12 lg:col-span-6">
        <UiTextarea
          v-model="translatedContent"
          :label="translationLabel"
          variant="outlined"
          rows="19"
          no-resize
          class="skill-editor"
          :readonly="translating || batchRunning"
        />
      </div>
    </div>
    <template #actions>
      <UiButton
        v-if="selectedSkill"
        icon="mdi-folder-marker-outline"
        title="复制路径"
        aria-label="复制 Skill 路径"
        variant="text"
        @click="copySkillPath(selectedSkill.path)"
      />
      <UiButton
        prepend-icon="mdi-content-copy"
        :disabled="!selectedSkill || selectedSkill.readOnly || batchRunning || translationInProgress"
        variant="tonal"
        @click="openSelectedCopy"
        >复制到 Agent</UiButton
      >
      <UiButton
        prepend-icon="mdi-translate"
        color="primary"
        :loading="translating"
        :disabled="
          translationInProgress ||
          batchStarting ||
          batchRunning ||
          !selectedSkill?.valid ||
          selectedSkill.hasTranslation ||
          !originalContent ||
          !translationModel
        "
        @click="translateSkill"
        >翻译并保存</UiButton
      >
      <UiButton
        prepend-icon="mdi-content-save"
        :disabled="!translatedContent || savingBackup || translating || batchRunning"
        :loading="savingBackup"
        @click="() => saveBackup()"
        >保存译文</UiButton
      >
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { batchRunning, batchStarting, translationInProgress } from '@/features/extensions/skills/composables/translationBatch'
import { sourceName } from '@/features/extensions/skills/composables/skillsCatalog'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog, channels, translation } = useSkillsPage()
const { selectedSkill, copySkillPath, openSelectedCopy } = catalog
const { translationChannelOptions, translationRecommendation } = channels
const {
  detailDialog,
  detailError,
  translationLabel,
  originalContent,
  translatedContent,
  translating,
  savingBackup,
  translationChannel,
  translationModel,
  translationModelOptions,
  translationModelsLoading,
  translationModelsError,
  selectedDisplayName,
  skillNote,
  saveSkillNote,
  savingNote,
  translateSkill,
  saveBackup
} = translation
</script>

<style scoped>
@reference "@/styles/index.css";

.skill-editor :deep(textarea) {
  @apply overflow-y-auto;
}
</style>
