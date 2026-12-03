// 技能详情与逐条翻译：草稿状态机、渠道/模型联动、译文保存与全局备注。
import { computed, reactive, ref } from 'vue'
import { api } from '@/api'
import type { ManagedSkill } from '@/api'
import { useAuthStore } from '@/shared/stores/auth'
import { useToast } from '@/shared/composables/useToast'
import { translateSkillDocument } from '@/features/extensions/skills/services/translation'
import { batchRunning, batchStarting, translationInProgress } from '@/features/extensions/skills/composables/translationBatch'
import {
  TRANSLATION_PROTOCOL_LABELS,
  createTranslationState,
  normalizeTranslationModel,
  type TranslationCatalog,
  type TranslationState
} from '@/features/extensions/skills/composables/translationCatalog'
import type { SkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'

export const skillStateKey = (skill: ManagedSkill) => `${skill.locationKey}:${skill.name}`

export function createSkillTranslation(channels: TranslationCatalog, catalog: SkillsCatalog) {
  const { showToast } = useToast()

  let disposed = false
  let translationController: AbortController | null = null
  const detailDialog = ref(false)
  const savingNote = ref(false)
  const translationStates = reactive<Record<string, TranslationState>>({})
  const inactiveTranslationState: TranslationState = createTranslationState()

  const ensureTranslationState = (skill: ManagedSkill): TranslationState => {
    const key = skillStateKey(skill)
    if (!translationStates[key]) {
      translationStates[key] = createTranslationState()
    }
    return translationStates[key]
  }
  const selectedSkillKey = computed(() => (catalog.selectedSkill.value ? skillStateKey(catalog.selectedSkill.value) : ''))
  const activeTranslationState = computed(() =>
    catalog.selectedSkill.value ? ensureTranslationState(catalog.selectedSkill.value) : inactiveTranslationState
  )
  const translationLabel = computed(() => {
    const skill = catalog.selectedSkill.value
    const language = skill?.language
    const target = skill?.translationLanguage ?? (language === 'zh' ? 'en' : 'zh')
    return target === 'en' ? '英文译文' : '中文译文'
  })
  const originalContent = computed(() => activeTranslationState.value.original)
  const translatedContent = computed({
    get: () => activeTranslationState.value.translated,
    set: value => {
      activeTranslationState.value.translated = value
    }
  })
  const detailError = computed(() => activeTranslationState.value.error)
  const translating = computed(() => activeTranslationState.value.translating)
  const savingBackup = computed(() => activeTranslationState.value.saving)
  const translationChannel = computed({
    get: () => activeTranslationState.value.channel,
    set: value => {
      const skill = catalog.selectedSkill.value
      if (!skill) return
      const state = ensureTranslationState(skill)
      if (state.channel === value) return
      state.channel = value
      state.model = ''
      if (value) void channels.loadTranslationModels(value, state)
    }
  })
  const translationModel = computed({
    get: () => activeTranslationState.value.model,
    set: value => {
      activeTranslationState.value.model = value
    }
  })
  const translationModelOptions = computed(() => activeTranslationState.value.modelOptions)
  const translationModelsLoading = computed(() => activeTranslationState.value.modelsLoading)
  const translationModelsError = computed(() => activeTranslationState.value.modelsError)
  const selectedDisplayName = computed(() =>
    catalog.selectedSkill.value ? catalog.displaySkillName(catalog.selectedSkill.value) : ''
  )
  const skillNote = computed({
    get: () => catalog.selectedSkill.value?.note || '',
    set: value => {
      if (catalog.selectedSkill.value) catalog.selectedSkill.value.note = value
    }
  })

  const openSkill = async (skill: ManagedSkill, translateImmediately = false) => {
    catalog.selectedSkill.value = skill
    const state = ensureTranslationState(skill)
    if (state.translating) {
      detailDialog.value = true
      return
    }
    if (!state.channel || !channels.translationChannelByKey(state.channel)) {
      state.channel = channels.defaultChannelKey.value
      state.model = channels.recommendedTranslation.value?.row.model ?? ''
      state.modelOptions = []
    }
    const modelLoad =
      state.channel && !state.modelOptions.length && !state.modelsLoading
        ? channels.loadTranslationModels(state.channel, state)
        : undefined
    state.error = ''
    detailDialog.value = true
    try {
      const [contentResult, backupResult] = await Promise.all([
        api.getSkillContent(skill.locationKey, skill.name),
        api.getLatestSkillBackup(skill.locationKey, skill.name)
      ])
      const originalChanged = Boolean(state.original && state.original !== contentResult.content)
      if (originalChanged) {
        state.translationRequestId++
        state.translating = false
        state.translated = ''
      }
      state.original = contentResult.content
      state.language = contentResult.language
      skill.language = contentResult.language
      skill.hasTranslation = backupResult.found
      skill.translatedName = backupResult.translatedName
      skill.translatedDescription = backupResult.translatedDescription
      skill.translationLanguage = backupResult.translationLanguage
      if (backupResult.found && backupResult.translated) {
        state.translated = backupResult.translated
      } else if (originalChanged) {
        state.error = '原 Skill 已更新，旧译文已清除'
      }
    } catch (loadError) {
      state.error = loadError instanceof Error ? loadError.message : '读取 Skill 失败'
      return
    }
    if (translateImmediately && !skill.hasTranslation && !batchRunning.value && !translationInProgress.value) {
      if (!state.model) await modelLoad
      if (detailDialog.value && selectedSkillKey.value === skillStateKey(skill)) await translateSkill()
    }
  }

  const saveSkillNote = async () => {
    const skill = catalog.selectedSkill.value
    if (!skill) return
    savingNote.value = true
    try {
      const result = await api.updateSkillNote(skill.name, skill.note || '')
      catalog.skills.value.forEach(item => {
        if (item.name === skill.name) item.note = result.note
      })
      showToast(result.note ? '全局备注已保存' : '全局备注已清空', 'success')
    } catch (noteError) {
      showToast(noteError instanceof Error ? noteError.message : '保存备注失败', 'error')
    } finally {
      savingNote.value = false
    }
  }

  const performTranslation = async (skill: ManagedSkill): Promise<void> => {
    const state = ensureTranslationState(skill)
    if (!state.original || state.translating || translationInProgress.value) {
      state.error = !state.original ? 'Skill 内容为空，无法翻译' : '已有翻译任务正在执行'
      throw new Error(state.error)
    }
    const original = state.original
    const requestId = ++state.translationRequestId
    const accessKey = useAuthStore().apiKey
    if (!accessKey) {
      state.error = '未找到管理界面访问密钥'
      throw new Error(state.error)
    }
    translationInProgress.value = true
    state.translating = true
    state.error = ''
    try {
      const model = normalizeTranslationModel(state.model)
      const selectedChannel = state.channel ? channels.translationChannelByKey(state.channel) : undefined
      if (!selectedChannel) throw new Error('请选择可用的文本生成协议渠道后再翻译')
      if (!model) throw new Error('请选择或输入用于翻译的模型 ID')
      const protocol = selectedChannel.protocol
      const controller = new AbortController()
      translationController = controller
      const auth = useAuthStore()
      const generation = auth.generation
      if (skill.locationKey !== 'project') {
        await api.archiveSkill(skill.locationKey, skill.name, controller.signal)
        controller.signal.throwIfAborted()
        if (disposed || generation !== auth.generation || state.translationRequestId !== requestId)
          throw new Error('页面、会话或原文已变更，本次翻译未开始')
      }
      const translated = await translateSkillDocument({
        protocol,
        channelIndex: selectedChannel.channel.index,
        model,
        original,
        language: state.language === 'zh' ? '英文' : '简体中文',
        signal: controller.signal,
        onUpdate: value => {
          if (!disposed && state.translationRequestId === requestId) state.translated = value
        }
      })
      controller.signal.throwIfAborted()
      if (disposed || auth.generation !== generation || state.translationRequestId !== requestId)
        throw new Error('页面、会话或原文已变更，本次翻译未保存')
      state.translated = translated
      await saveBackup({ automatic: true, skill, state, original })
    } catch (translationError) {
      if (disposed) return
      if (state.translationRequestId !== requestId) throw new Error('原 Skill 已变更，本次翻译未保存')
      state.error =
        translationError instanceof DOMException && translationError.name === 'AbortError'
          ? '翻译已取消；已接收内容仅保留为草稿'
          : translationError instanceof DOMException && translationError.name === 'TimeoutError'
            ? '翻译超过等待时间；已接收内容仅保留为草稿'
            : translationError instanceof Error
              ? translationError.message
              : '翻译失败'
      showToast(`${skill.name}：${state.error}`, 'error')
      throw new Error(state.error)
    } finally {
      translationController = null
      translationInProgress.value = false
      if (state.translationRequestId === requestId) state.translating = false
    }
  }

  const canTranslate = (skill: ManagedSkill | null): skill is ManagedSkill =>
    !!skill?.valid && !skill.hasTranslation && !batchStarting.value && !batchRunning.value && !translationInProgress.value

  const translateSkill = async () => {
    const skill = catalog.selectedSkill.value
    if (!canTranslate(skill)) return
    try {
      await performTranslation(skill)
      return true
    } catch (error) {
      ensureTranslationState(skill).error = error instanceof Error ? error.message : String(error)
      return false
    }
  }
  const translateSkillFromList = (skill: ManagedSkill) => {
    if (!canTranslate(skill)) return
    return openSkill(skill, true)
  }

  const saveBackup = async ({
    automatic = false,
    skill = catalog.selectedSkill.value,
    state = skill ? ensureTranslationState(skill) : undefined,
    original = state?.original || ''
  }: { automatic?: boolean; skill?: ManagedSkill | null; state?: TranslationState; original?: string } = {}) => {
    if (!skill || !state?.translated.trim() || !original) {
      if (automatic) throw new Error('翻译完成，但没有可保存的译文内容')
      return
    }
    state.saving = true
    try {
      const channel = typeof state.channel === 'string' ? channels.translationChannelByKey(state.channel) : undefined
      const channelName = channel
        ? `${TRANSLATION_PROTOCOL_LABELS[channel.protocol]} · ${channel.channel.name}`
        : undefined
      const result = await api.backupSkill({
        locationKey: skill.locationKey,
        name: skill.name,
        original,
        translated: state.translated,
        model: state.model,
        channelName,
        automatic
      })
      const current = catalog.skills.value.find(item => skillStateKey(item) === skillStateKey(skill))
      const presentation = {
        hasTranslation: true,
        language: state.language,
        translatedName: result.translatedName,
        translatedDescription: result.translatedDescription,
        translationLanguage: result.translationLanguage
      }
      Object.assign(skill, presentation)
      if (current && current !== skill) Object.assign(current, presentation)
      if (skill.locationKey !== 'project') void catalog.loadSkills()
      showToast(automatic ? '翻译完成，已自动保存' : `翻译备份已保存到 ${result.path}`, 'success')
    } catch (saveError) {
      const message =
        saveError instanceof Error ? `译文已生成，但保存失败：${saveError.message}` : '译文已生成，但保存备份失败'
      if (automatic) throw new Error(message)
      state.error = message
    } finally {
      state.saving = false
    }
  }

  const dispose = () => {
    disposed = true
    translationController?.abort()
  }

  return {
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
    translationStates,
    openSkill,
    translateSkill,
    translateSkillFromList,
    saveBackup,
    dispose
  }
}

export type SkillTranslation = ReturnType<typeof createSkillTranslation>
