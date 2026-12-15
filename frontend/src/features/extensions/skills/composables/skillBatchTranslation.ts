// 批量翻译项目技能：弹窗配置、渠道/模型选择与任务启动。
import { useToast } from '@/shared/composables/useToast'
import { computed, reactive, ref, toRef, watch } from 'vue'
import {
  batchResult,
  batchRunning,
  batchStarting,
  pendingProjectTranslations,
  startSkillTranslation,
  translationInProgress
} from '@/features/extensions/skills/composables/translationBatch'
import {
  createTranslationState,
  normalizeTranslationModel,
  type TranslationCatalog
} from '@/features/extensions/skills/composables/translationCatalog'
import type { SkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'

export function createSkillBatchTranslation(channels: TranslationCatalog, catalog: SkillsCatalog) {
  const batchDialog = ref(false)
  const batchStartError = ref('')
  const batchResultDialog = ref(false)
  const batchConfig = reactive(createTranslationState())
  const batchChannel = toRef(batchConfig, 'channel')
  // null 表示翻译全部待翻译项目技能；数组表示只翻译选中的技能
  const batchNames = ref<string[] | null>(null)
  const batchTargets = computed(() => {
    const pending = pendingProjectTranslations(catalog.skills.value)
    if (!batchNames.value) return pending
    const wanted = new Set(batchNames.value)
    return pending.filter(skill => wanted.has(skill.name))
  })

  const batchModel = toRef(batchConfig, 'model')
  const batchModelOptions = computed(() => batchConfig.modelOptions)
  const batchConfigLoading = computed(() => batchConfig.modelsLoading)
  const batchConfigError = computed(() => batchConfig.modelsError)
  watch([batchDialog, batchChannel], ([open, channel]) => {
    if (!open) return
    const recommended = channels.recommendedTranslation.value
    batchConfig.model = recommended && recommended.target.key === channel ? recommended.row.model : ''
    void channels.loadTranslationModels(channel, batchConfig)
  })

  const openBatchTranslation = (names?: string[]) => {
    if (translationInProgress.value || batchRunning.value) return
    batchNames.value = names && names.length ? names : null
    if (!batchTargets.value.length) {
      useToast().showToast('所选技能中没有待翻译的有效项目副本', 'info')
      return
    }
    batchStartError.value = ''
    batchChannel.value = channels.defaultChannelKey.value
    batchDialog.value = true
  }

  const translateAllSkills = async () => {
    const selected = batchChannel.value ? channels.translationChannelByKey(batchChannel.value) : undefined
    const model = normalizeTranslationModel(batchModel.value)
    if (!selected?.channel.id) {
      batchStartError.value = '所选渠道缺少稳定标识，请刷新渠道后重试'
      return
    }
    if (
      batchStarting.value ||
      batchRunning.value ||
      translationInProgress.value ||
      !model ||
      !batchTargets.value.length
    )
      return
    batchStartError.value = ''
    try {
      await startSkillTranslation(
        selected.channel.id,
        selected.protocol,
        model,
        batchTargets.value.map(item => item.name)
      )
      batchDialog.value = false
    } catch (error) {
      batchStartError.value = error instanceof Error ? error.message : String(error)
    }
  }

  watch(batchResult, (result, previous) => {
    if (!result || result.id === previous?.id) return
    void catalog.loadSkills()
  })

  return {
    batchDialog,
    batchStartError,
    batchChannel,
    batchResultDialog,
    batchNames,
    batchTargets,
    batchModel,
    batchModelOptions,
    batchConfigLoading,
    batchConfigError,
    batchResult,
    openBatchTranslation,
    translateAllSkills
  }
}

export type SkillBatchTranslation = ReturnType<typeof createSkillBatchTranslation>
