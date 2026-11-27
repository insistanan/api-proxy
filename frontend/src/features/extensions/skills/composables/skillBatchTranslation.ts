// 批量翻译项目技能：弹窗配置、渠道/模型选择与任务启动。
import { computed, reactive, ref, watch } from 'vue'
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
  type TranslationCatalog,
  type TranslationState
} from '@/features/extensions/skills/composables/translationCatalog'
import type { SkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'

export function createSkillBatchTranslation(channels: TranslationCatalog, catalog: SkillsCatalog) {
  const batchDialog = ref(false)
  const batchStartError = ref('')
  const batchChannel = ref<string | null>(null)
  const batchResultDialog = ref(false)
  const batchConfig = reactive<TranslationState>({ ...createTranslationState() })
  const batchTargets = computed(() => pendingProjectTranslations(catalog.skills.value))

  const batchModel = computed({
    get: () => batchConfig.model,
    set: value => {
      batchConfig.model = value
    }
  })
  const batchModelOptions = computed(() => batchConfig.modelOptions)
  const batchConfigLoading = computed(() => batchConfig.modelsLoading)
  const batchConfigError = computed(() => batchConfig.modelsError)
  watch([batchDialog, batchChannel], ([open, channel]) => {
    if (!open) return
    const recommended = channels.recommendedTranslation.value
    batchConfig.model = recommended && recommended.target.key === channel ? recommended.row.model : ''
    void channels.loadTranslationModels(channel, batchConfig)
  })

  const openBatchTranslation = () => {
    if (translationInProgress.value || batchRunning.value || !batchTargets.value.length) return
    const recommendation = channels.recommendedTranslation.value
    batchStartError.value = ''
    batchChannel.value =
      recommendation?.target.key ??
      channels.translationChannels.value.find(item => item.channel.defaultModel?.trim())?.key ??
      channels.translationChannels.value[0]?.key ??
      null
    batchDialog.value = true
  }

  const translateAllSkills = async () => {
    const selected = batchChannel.value ? channels.translationChannelByKey(batchChannel.value) : undefined
    const model = normalizeTranslationModel(batchModel.value)
    if (!selected?.channel.id) {
      batchStartError.value = '所选渠道缺少稳定标识，请刷新渠道后重试'
      return
    }
    if (batchStarting.value || batchRunning.value || translationInProgress.value || !model || !batchTargets.value.length)
      return
    batchStartError.value = ''
    try {
      await startSkillTranslation(selected.channel.id, selected.protocol, model)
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
