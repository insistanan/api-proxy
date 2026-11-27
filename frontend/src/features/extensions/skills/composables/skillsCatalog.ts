// 技能目录：列表与位置数据、筛选分页、显示语言切换及列表级操作（同步、导入、开关 Agent、复制、删除）。
import { computed, ref, watch } from 'vue'
import { api } from '@/api'
import type { ManagedSkill, SkillLanguage, SkillLocation } from '@/api'
import { useToast } from '@/shared/composables/useToast'
import { useClipboard } from '@/shared/composables/useClipboard'
import type { TranslationCatalog } from '@/features/extensions/skills/composables/translationCatalog'

const AGENT_SHORT_LABELS: Record<string, string> = {
  agents: 'Agents',
  'claude-code': 'Claude',
  codex: 'Codex',
  opencode: 'OpenCode',
  pi: 'pi',
  cursor: 'Cursor'
}

export const sourceName = (name: string) => name.replace(/\s*用户目录$/, '').replace(/^项目 Skills 目录$/, '项目 Skills')

const showsCounterpart = (skill: ManagedSkill, language: SkillLanguage) =>
  skill.language !== language && skill.translationLanguage === language
const skillNameInLanguage = (skill: ManagedSkill, language: SkillLanguage) =>
  (showsCounterpart(skill, language) ? skill.translatedName : skill.displayName) || skill.name
const skillDescriptionInLanguage = (skill: ManagedSkill, language: SkillLanguage) =>
  (showsCounterpart(skill, language) ? skill.translatedDescription : undefined) || skill.description

const fileToBase64 = (file: File) =>
  new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(new Error('读取文件失败'))
    reader.onload = () => {
      const value = String(reader.result || '')
      resolve(value.substring(value.indexOf(',') + 1))
    }
    reader.readAsDataURL(file)
  })

export function createSkillsCatalog(channels: TranslationCatalog) {
  const { showToast } = useToast()
  const { copyText } = useClipboard()

  const loading = ref(false)
  const syncing = ref(false)
  const consolidating = ref(false)
  const togglingKey = ref('')
  const error = ref('')
  const query = ref('')
  const agentFilter = ref('project')
  const locations = ref<SkillLocation[]>([])
  const skills = ref<ManagedSkill[]>([])
  const manifest = ref<Record<string, string[]>>({})
  const managedAgents = ref<string[]>([])
  const selectedSkill = ref<ManagedSkill | null>(null)
  const displayLanguage = ref<SkillLanguage>('zh')
  const importDialog = ref(false)
  const importFile = ref<File | null>(null)
  const importTargets = ref<string[]>([])
  const importing = ref(false)
  const copyDialog = ref(false)
  const copyTargets = ref<string[]>([])
  const copying = ref(false)
  const deleteDialog = ref(false)
  const deleting = ref(false)

  const agentOptions = computed(() => [
    { title: '全部来源', value: '' },
    ...locations.value.map(location => ({ title: sourceName(location.agent), value: location.key }))
  ])
  const writableLocations = computed(() =>
    locations.value
      .filter(location => !location.readOnly)
      .map(location => ({ ...location, agent: sourceName(location.agent) }))
  )
  const copyTargetLocations = computed(() =>
    writableLocations.value.filter(location => location.key !== selectedSkill.value?.locationKey)
  )
  const filteredSkills = computed(() => {
    const keyword = query.value.toLowerCase()
    return skills.value.filter(
      skill =>
        (!agentFilter.value || skill.locationKey === agentFilter.value) &&
        (!keyword ||
          `${skill.name} ${skill.displayName ?? ''} ${skill.description} ${skill.translatedName ?? ''} ${skill.translatedDescription ?? ''} ${skill.agent} ${skill.path}`
            .toLowerCase()
            .includes(keyword))
    )
  })
  // 搜索覆盖全部技能，表格只挂载当前页，避免为每条记录同时创建多个浮层和按钮。
  const skillsPage = ref(1)
  const skillsPageSize = 30
  const skillsPageCount = computed(() => Math.max(1, Math.ceil(filteredSkills.value.length / skillsPageSize)))
  const visibleSkills = computed(() =>
    filteredSkills.value.slice((skillsPage.value - 1) * skillsPageSize, skillsPage.value * skillsPageSize)
  )
  watch([query, agentFilter], () => {
    skillsPage.value = 1
  })
  watch(skillsPageCount, count => {
    skillsPage.value = Math.min(skillsPage.value, count)
  })
  const managedAgentItems = computed(() => {
    const keys =
      managedAgents.value.length > 0
        ? managedAgents.value
        : ['agents', 'claude-code', 'codex', 'opencode', 'pi', 'cursor']
    return keys.map(key => ({
      key,
      label: AGENT_SHORT_LABELS[key] || locations.value.find(item => item.key === key)?.agent || key
    }))
  })
  const isAgentEnabled = (skillName: string, agentKey: string) => (manifest.value[skillName] ?? []).includes(agentKey)
  const displaySkillName = (skill: ManagedSkill) => skillNameInLanguage(skill, displayLanguage.value)
  const displaySkillDescription = (skill: ManagedSkill) => skillDescriptionInLanguage(skill, displayLanguage.value)

  const loadSkills = async () => {
    loading.value = true
    error.value = ''
    try {
      const data = await api.getSkills()
      locations.value = data.locations
      skills.value = data.skills
      manifest.value = data.manifest ?? {}
      managedAgents.value = data.managedAgents ?? []
      try {
        await channels.loadTranslationChannels()
        await channels.loadTranslationAvailability()
      } catch (channelError) {
        channels.translationChannels.value = []
        error.value =
          channelError instanceof Error
            ? `Skills 已加载，但翻译渠道不可用：${channelError.message}`
            : 'Skills 已加载，但翻译渠道不可用'
      }
    } catch (loadError) {
      error.value = loadError instanceof Error ? loadError.message : '加载 Skills 失败'
    } finally {
      loading.value = false
    }
  }

  const toggleSkillAgent = async (skillName: string, agentKey: string) => {
    const lockKey = `${skillName}:${agentKey}`
    if (togglingKey.value) return
    const nextEnabled = !isAgentEnabled(skillName, agentKey)
    togglingKey.value = lockKey
    try {
      const res = await api.toggleSkillAgent(skillName, agentKey, nextEnabled)
      manifest.value = res.manifest ?? {}
      const label = AGENT_SHORT_LABELS[agentKey] || agentKey
      showToast(`${skillName} 已在 ${label} ${nextEnabled ? '启用并同步' : '禁用并移除'}`, 'success')
      await loadSkills()
    } catch (toggleError) {
      showToast(toggleError instanceof Error ? toggleError.message : '切换 Skill Agent 状态失败', 'error')
    } finally {
      togglingKey.value = ''
    }
  }

  const syncManifest = async () => {
    if (syncing.value) return
    syncing.value = true
    try {
      const res = await api.syncSkills()
      const { synced, removed, skipped, errors } = res.report
      const summary = `同步 ${synced}，清理 ${removed}，跳过 ${skipped}${errors?.length ? `，失败 ${errors.length}` : ''}`
      showToast(summary, errors?.length ? 'error' : 'success')
      await loadSkills()
    } catch (syncError) {
      showToast(syncError instanceof Error ? syncError.message : '同步 Skills 失败', 'error')
    } finally {
      syncing.value = false
    }
  }

  const defaultInstallTargets = () =>
    writableLocations.value.filter(location => location.key === 'project').map(location => location.key)
  const openImport = () => {
    importFile.value = null
    importTargets.value = defaultInstallTargets()
    importDialog.value = true
  }

  const consolidateInstalledSkills = async () => {
    consolidating.value = true
    try {
      const result = await api.consolidateSkills()
      const conflictText = result.duplicates > 0 ? `，${result.duplicates} 个重复名称保留项目副本` : ''
      showToast(`已统一归档 ${result.total} 个 Skill，新导入 ${result.imported} 个${conflictText}`, 'success')
      await loadSkills()
    } catch (consolidateError) {
      showToast(consolidateError instanceof Error ? consolidateError.message : '导入现有 Skill 失败', 'error')
    } finally {
      consolidating.value = false
    }
  }

  const filterByAgent = (locationKey: string) => {
    agentFilter.value = agentFilter.value === locationKey ? '' : locationKey
  }

  const importSelected = async () => {
    if (!importFile.value) return
    importing.value = true
    try {
      const file = importFile.value
      const base64 = await fileToBase64(file)
      const result = await api.importSkill(file.name, base64, importTargets.value)
      showToast(`已安装 ${result.name}`, 'success')
      importDialog.value = false
      await loadSkills()
    } catch (importError) {
      showToast(importError instanceof Error ? importError.message : '导入 Skill 失败', 'error')
    } finally {
      importing.value = false
    }
  }

  const openCopy = (skill: ManagedSkill) => {
    if (skill.readOnly) return
    selectedSkill.value = skill
    copyTargets.value = []
    copyDialog.value = true
  }
  const openSelectedCopy = () => {
    if (selectedSkill.value) openCopy(selectedSkill.value)
  }

  const copySelected = async () => {
    if (!selectedSkill.value || copyTargets.value.length === 0) return
    copying.value = true
    try {
      const result = await api.copySkill(selectedSkill.value.locationKey, selectedSkill.value.name, copyTargets.value)
      showToast(`已复制 ${result.name} 到 ${result.targets.length} 个 Agent`, 'success')
      copyDialog.value = false
      await loadSkills()
    } catch (copyError) {
      showToast(copyError instanceof Error ? copyError.message : '复制 Skill 失败', 'error')
    } finally {
      copying.value = false
    }
  }

  const confirmDelete = (skill: ManagedSkill) => {
    selectedSkill.value = skill
    deleteDialog.value = true
  }
  const deleteSelected = async () => {
    if (!selectedSkill.value) return
    deleting.value = true
    try {
      await api.deleteSkill(selectedSkill.value.locationKey, selectedSkill.value.name)
      showToast('Skill 已删除', 'success')
      deleteDialog.value = false
      await loadSkills()
    } catch (deleteError) {
      showToast(deleteError instanceof Error ? deleteError.message : '删除失败', 'error')
    } finally {
      deleting.value = false
    }
  }

  const copySkillPath = (path: string) => {
    void copyText(path, '路径已复制')
  }

  return {
    loading,
    syncing,
    consolidating,
    togglingKey,
    error,
    query,
    agentFilter,
    locations,
    skills,
    selectedSkill,
    displayLanguage,
    importDialog,
    importFile,
    importTargets,
    importing,
    copyDialog,
    copyTargets,
    copying,
    deleteDialog,
    deleting,
    agentOptions,
    writableLocations,
    copyTargetLocations,
    filteredSkills,
    skillsPage,
    skillsPageSize,
    skillsPageCount,
    visibleSkills,
    managedAgentItems,
    isAgentEnabled,
    displaySkillName,
    displaySkillDescription,
    loadSkills,
    toggleSkillAgent,
    syncManifest,
    defaultInstallTargets,
    openImport,
    consolidateInstalledSkills,
    filterByAgent,
    importSelected,
    openCopy,
    openSelectedCopy,
    copySelected,
    confirmDelete,
    deleteSelected,
    copySkillPath
  }
}

export type SkillsCatalog = ReturnType<typeof createSkillsCatalog>
