import { useSearchReturn } from '@/shared/composables/useSearchReturn'
import { runWithBusy } from '@/shared/composables/runWithBusy'
// 技能目录：列表与位置数据、筛选分页、显示语言切换及列表级操作（同步、导入、开关 Agent、复制、删除）。
import { computed, ref, shallowRef, watch, type Ref } from 'vue'
import type { ManagedSkill, SkillLanguage, SkillLocation } from '@/types'
import { skillsApi } from '@/api/skills'
import { ApiError } from '@/shared/services/http'

import { useToast, type ToastType } from '@/shared/composables/useToast'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useClipboard } from '@/shared/composables/useClipboard'

const AGENT_SHORT_LABELS: Record<string, string> = {
  agents: '通用',
  'claude-code': 'Claude',
  codex: 'Codex',
  opencode: 'OpenCode',
  pi: 'pi',
  cursor: 'Cursor'
}

export const sourceName = (name: string) =>
  name.replace(/\s*用户目录$/, '').replace(/^项目 Skills 目录$/, '项目 Skills')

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

type ShowToast = ReturnType<typeof useToast>['showToast']
type SkillNotice = { message: string; type?: ToastType }

function createSkillWriter(loadSkills: () => Promise<void>, showToast: ShowToast) {
  return async (
    busy: Ref<boolean>,
    change: () => Promise<string | SkillNotice>,
    options: { failure?: string; dialog?: Ref<boolean>; after?: () => void } = {}
  ) => {
    if (busy.value) return
    return runWithBusy(
      busy,
      async () => {
        const result = await change()
        if (typeof result === 'string') showToast(result, 'success')
        else showToast(result.message, result.type ?? 'success')
        if (options.dialog) options.dialog.value = false
        options.after?.()
        await loadSkills()
      },
      error => {
        if (!options.failure) throw error
        showToast(error instanceof Error ? error.message : options.failure, 'error')
      }
    )
  }
}

type SkillWriter = ReturnType<typeof createSkillWriter>

interface SkillsViewSources {
  locations: Ref<SkillLocation[]>
  skills: Ref<ManagedSkill[]>
  manifest: Ref<Record<string, string[]>>
  managedAgents: Ref<string[]>
  displayLanguage: Ref<SkillLanguage>
  query: Ref<string>
  agentFilter: Ref<string>
  groupFilter: Ref<string>
  aiSelectedIds: Ref<string[] | null>
}

function normalizeSkillSearch(value: string) {
  return value.normalize('NFKC').toLowerCase().trim()
}

function buildSkillSearchMap(skills: ManagedSkill[]) {
  return new Map(
    skills.map(skill => [
      skill,
      normalizeSkillSearch(
        [
          skill.name,
          skill.displayName,
          skill.description,
          skill.translatedName,
          skill.translatedDescription,
          skill.agent,
          skill.path,
          skill.group
        ].join(' ')
      )
    ])
  )
}

function buildAiRank(selectedIds: string[] | null) {
  if (selectedIds === null) return null
  const exact = new Map<string, number>()
  const byName = new Map<string, number>()
  selectedIds.forEach((id, index) => {
    if (!exact.has(id)) exact.set(id, index)
    const sep = id.indexOf(':')
    const name = sep >= 0 ? id.slice(sep + 1) : id
    if (!byName.has(name)) byName.set(name, index)
  })
  return { exact, byName }
}

function compareSkillCopyOrder(left: ManagedSkill, right: ManagedSkill) {
  const byName = left.name.localeCompare(right.name)
  if (byName !== 0) return byName
  if (left.locationKey === 'project' && right.locationKey !== 'project') return -1
  if (right.locationKey === 'project' && left.locationKey !== 'project') return 1
  return left.agent.localeCompare(right.agent)
}

// 列表派生视图：筛选项、搜索、分页与 Agent 开关状态。须在 setup 中同步调用。
function createSkillsView(sources: SkillsViewSources) {
  const {
    locations,
    skills,
    manifest,
    managedAgents,
    displayLanguage,
    query,
    agentFilter,
    groupFilter,
    aiSelectedIds
  } = sources
  const agentOptions = computed(() => [
    { title: '全部来源', value: '' },
    ...locations.value.map(location => ({ title: sourceName(location.agent), value: location.key }))
  ])
  // 分组列表由所有 Skill 的 group 字段派生，与后端 .metadata 一一对应。
  const groupOptions = computed(() => [
    { title: '全部分组', value: '' },
    ...[...new Set(skills.value.map(skill => skill.group).filter((group): group is string => !!group))]
      .sort((left, right) => left.localeCompare(right, 'zh-Hans-CN'))
      .map(group => ({ title: group, value: group }))
  ])
  const writableLocations = computed(() =>
    locations.value
      .filter(location => !location.readOnly)
      .map(location => ({ ...location, agent: sourceName(location.agent) }))
  )
  const extraInstallLocations = computed(() => writableLocations.value.filter(location => location.key !== 'project'))
  const searchText = computed(() => buildSkillSearchMap(skills.value))
  const projectSkillByName = computed(() => {
    const map = new Map<string, ManagedSkill>()
    for (const skill of skills.value) {
      if (skill.locationKey === 'project') map.set(skill.name, skill)
    }
    return map
  })
  const aiRank = computed(() => buildAiRank(aiSelectedIds.value))
  const matches = computed(() => {
    const keyword = normalizeSkillSearch(query.value)
    const rank = aiRank.value
    const found = skills.value.filter(
      skill =>
        (rank === null || rank.exact.has(`${skill.locationKey}:${skill.name}`) || rank.byName.has(skill.name)) &&
        (!agentFilter.value || skill.locationKey === agentFilter.value) &&
        (!groupFilter.value || skill.group === groupFilter.value) &&
        (!keyword || searchText.value.get(skill)?.includes(keyword))
    )
    if (rank) {
      const exactPos = (skill: ManagedSkill) => rank.exact.get(`${skill.locationKey}:${skill.name}`) ?? Infinity
      const namePos = (skill: ManagedSkill) => rank.byName.get(skill.name) ?? Infinity
      return found.sort((a, b) => namePos(a) - namePos(b) || exactPos(a) - exactPos(b) || compareSkillCopyOrder(a, b))
    }
    return found.sort(compareSkillCopyOrder)
  })
  const mergeCopies = ref(true)
  const grouped = computed(() => {
    const groups = new Map<string, ManagedSkill[]>()
    for (const skill of matches.value) {
      const copies = groups.get(skill.name) ?? []
      if (skill.locationKey === 'project') copies.unshift(skill)
      else copies.push(skill)
      groups.set(skill.name, copies)
    }
    return groups
  })
  const filteredSkills = computed(() => {
    if (!mergeCopies.value) return matches.value
    const merged = Array.from(grouped.value.values(), copies => copies[0]!)
    const rank = aiRank.value
    if (rank) {
      return merged.sort(
        (a, b) =>
          (rank.byName.get(a.name) ?? Infinity) - (rank.byName.get(b.name) ?? Infinity) || a.name.localeCompare(b.name)
      )
    }
    return merged.sort((a, b) => a.name.localeCompare(b.name))
  })
  const searchSession = ref(0)
  // 搜索覆盖全部技能，表格只挂载当前页，避免为每条记录同时创建多个浮层和按钮。
  const skillsPage = ref(1)
  const skillsPageSize = 30
  const skillsPageCount = computed(() => Math.max(1, Math.ceil(filteredSkills.value.length / skillsPageSize)))
  const visibleSkills = computed(() =>
    filteredSkills.value.slice((skillsPage.value - 1) * skillsPageSize, skillsPage.value * skillsPageSize)
  )
  watch(
    [query, agentFilter, groupFilter, mergeCopies],
    () => {
      skillsPage.value = 1
    },
    { flush: 'sync' }
  )
  useSearchReturn(aiSelectedIds, () => {
    const previousPage = skillsPage.value
    skillsPage.value = 1
    return () => {
      skillsPage.value = previousPage
    }
  })
  watch(skillsPageCount, count => {
    skillsPage.value = Math.min(skillsPage.value, count)
  })
  const managedAgentItems = computed(() => {
    const keys = managedAgents.value.length > 0 ? managedAgents.value : Object.keys(AGENT_SHORT_LABELS)
    return keys.map(key => ({
      key,
      label: AGENT_SHORT_LABELS[key] || locations.value.find(item => item.key === key)?.agent || key
    }))
  })
  const isAgentEnabled = (skillName: string, agentKey: string) => (manifest.value[skillName] ?? []).includes(agentKey)
  const listedCopies = computed(() => new Set(skills.value.map(skill => `${skill.locationKey}:${skill.name}`)))
  const isAgentCopyMissing = (skillName: string, agentKey: string) =>
    isAgentEnabled(skillName, agentKey) &&
    !locations.value.find(location => location.key === agentKey)?.error &&
    !listedCopies.value.has(`${agentKey}:${skillName}`)
  const hasUnmanagedAgentCopy = (skillName: string, agentKey: string) =>
    !isAgentEnabled(skillName, agentKey) && listedCopies.value.has(`${agentKey}:${skillName}`)
  const hasProjectCopy = (skillName: string) => projectSkillByName.value.has(skillName)
  const canManageAgents = (skill: ManagedSkill) => !skill.readOnly || hasProjectCopy(skill.name)
  const displaySkillName = (skill: ManagedSkill) => skillNameInLanguage(skill, displayLanguage.value)
  const displaySkillDescription = (skill: ManagedSkill) => skillDescriptionInLanguage(skill, displayLanguage.value)

  return {
    agentOptions,
    groupOptions,
    writableLocations,
    extraInstallLocations,
    filteredSkills,
    grouped,
    mergeCopies,
    searchSession,
    skillsPage,
    skillsPageSize,
    skillsPageCount,
    visibleSkills,
    managedAgentItems,
    isAgentEnabled,
    isAgentCopyMissing,
    hasUnmanagedAgentCopy,
    hasProjectCopy,
    canManageAgents,
    displaySkillName,
    displaySkillDescription
  }
}

interface SkillBatchDeps {
  skills: Ref<ManagedSkill[]>
  visibleSkills: { value: ManagedSkill[] }
  write: SkillWriter
}

// 选择按 Skill 名聚合：同名 Skill 的分组是项目级共享元数据，跨目录副本视为同一条。
function createSkillBatchOps({ skills, visibleSkills, write }: SkillBatchDeps) {
  const selectedNames = ref<Set<string>>(new Set())
  const groupDialog = ref(false)
  const groupInput = ref('')
  const groupSaving = ref(false)
  const selectedCount = computed(() => selectedNames.value.size)
  const isNameSelected = (name: string) => selectedNames.value.has(name)
  const toggleSelectName = (name: string, selected: boolean) => {
    const next = new Set(selectedNames.value)
    if (selected) next.add(name)
    else next.delete(name)
    selectedNames.value = next
  }
  const allVisibleSelected = computed(
    () => visibleSkills.value.length > 0 && visibleSkills.value.every(skill => selectedNames.value.has(skill.name))
  )
  const toggleSelectAllVisible = (selected: boolean) => {
    const next = new Set(selectedNames.value)
    for (const skill of visibleSkills.value) {
      if (selected) next.add(skill.name)
      else next.delete(skill.name)
    }
    selectedNames.value = next
  }
  const clearSelection = () => {
    selectedNames.value = new Set()
  }
  const openBatchGroup = () => {
    if (selectedNames.value.size === 0) return
    // 选中项已在同一分组时预填该组，便于直接改名或清空
    const groups = new Set(
      skills.value.filter(skill => selectedNames.value.has(skill.name)).map(skill => skill.group || '')
    )
    groupInput.value = groups.size === 1 ? [...groups][0]! : ''
    groupDialog.value = true
  }
  const applyBatchGroup = () => {
    const names = [...selectedNames.value]
    if (names.length === 0) return
    const group = (groupInput.value || '').trim()
    return write(
      groupSaving,
      async () => {
        await skillsApi.setSkillGroup(names, group)
        return group ? `已将 ${names.length} 个 Skill 归入「${group}」` : `已清除 ${names.length} 个 Skill 的分组`
      },
      { failure: '保存分组失败', dialog: groupDialog, after: clearSelection }
    )
  }

  return {
    selectedNames,
    selectedCount,
    isNameSelected,
    toggleSelectName,
    allVisibleSelected,
    toggleSelectAllVisible,
    clearSelection,
    groupDialog,
    groupInput,
    groupSaving,
    openBatchGroup,
    applyBatchGroup
  }
}

interface SkillTransferDeps {
  skills: Ref<ManagedSkill[]>
  selectedSkill: Ref<ManagedSkill | null>
  selectedNames: Ref<Set<string>>
  clearSelection: () => void
  writableLocations: { value: SkillLocation[] }
  write: SkillWriter
}

function createSkillTransferOps({
  skills,
  selectedSkill,
  selectedNames,
  clearSelection,
  writableLocations,
  write
}: SkillTransferDeps) {
  // null 表示按名称处理选中项；单项操作固定弹窗打开时的副本。
  const copySource = ref<ManagedSkill | null>(null)
  const deleteSource = ref<ManagedSkill | null>(null)
  const copyDialog = ref(false)
  const copyTargets = ref<string[]>([])
  const copying = ref(false)
  const deleteDialog = ref(false)
  const deleting = ref(false)
  const copyTargetLocations = computed(() =>
    writableLocations.value.filter(location => location.key !== copySource.value?.locationKey)
  )
  const batchSourceFor = (name: string) => {
    const writable = skills.value.filter(skill => skill.name === name && !skill.readOnly)
    return writable.find(skill => skill.locationKey === 'project') ?? writable[0]
  }
  const openCopy = (skill: ManagedSkill | null = null) => {
    if (skill?.readOnly || (!skill && selectedNames.value.size === 0)) return
    if (skill) selectedSkill.value = skill
    copySource.value = skill
    copyTargets.value = []
    copyDialog.value = true
  }
  const openSelectedCopy = () => {
    if (selectedSkill.value) openCopy(selectedSkill.value)
  }
  const openBatchCopy = () => openCopy()
  const copySkills = () => {
    const single = copySource.value
    const names = single ? [single.name] : [...selectedNames.value]
    const targetKeys = [...copyTargets.value]
    if (names.length === 0 || targetKeys.length === 0) return
    return write(
      copying,
      async () => {
        const failures: string[] = []
        let copied = 0
        let destinations = 0
        for (const name of names) {
          const source = single ?? batchSourceFor(name)
          if (!source) {
            failures.push(`${name}: 没有可写的来源副本`)
            continue
          }
          const targets = single ? targetKeys : targetKeys.filter(key => key !== source.locationKey)
          if (targets.length === 0) {
            failures.push(`${name}: 复制目标与来源目录相同`)
            continue
          }
          try {
            const result = await skillsApi.copySkill(source.locationKey, name, targets)
            if (single) return `已复制 ${result.name} 到 ${result.targets.length} 个 Agent`
            destinations += result.targets.length
            copied++
          } catch (copyError) {
            if (single) throw copyError
            failures.push(
              `${name} → ${targets.join('、')} · ${copyError instanceof Error ? copyError.message : String(copyError)}`
            )
          }
        }
        return failures.length
          ? { message: `批量复制存在失败（成功 ${copied}）：${failures.join('；')}`, type: 'error' }
          : `已复制 ${copied} 个 Skill，共 ${destinations} 份`
      },
      {
        failure: single ? '复制 Skill 失败' : undefined,
        dialog: copyDialog,
        after: single ? undefined : clearSelection
      }
    )
  }
  const confirmDelete = (skill: ManagedSkill | null = null) => {
    if (!skill && selectedNames.value.size === 0) return
    if (skill) selectedSkill.value = skill
    deleteSource.value = skill
    deleteDialog.value = true
  }
  const openBatchDelete = () => confirmDelete()
  const deleteSkills = () => {
    const single = deleteSource.value
    const names = single ? [single.name] : [...selectedNames.value]
    if (names.length === 0) return
    return write(
      deleting,
      async () => {
        const failures: string[] = []
        for (const name of names) {
          const copies = single ? [single] : skills.value.filter(skill => skill.name === name)
          // Agent 目录副本先删，项目副本最后删，保证 manifest 收敛。
          const ordered = [
            ...copies.filter(copy => copy.locationKey !== 'project'),
            ...copies.filter(copy => copy.locationKey === 'project')
          ]
          for (const copy of ordered) {
            if (!single && copy.readOnly) continue
            try {
              await skillsApi.deleteSkill(copy.locationKey, name)
            } catch (deleteError) {
              if (single) throw deleteError
              failures.push(
                `${name} / ${sourceName(copy.agent)}: ${deleteError instanceof Error ? deleteError.message : String(deleteError)}`
              )
            }
          }
        }
        if (single) return 'Skill 已删除'
        return failures.length
          ? { message: `批量删除存在失败：${failures.join('；')}`, type: 'error' }
          : `已删除 ${names.length} 个 Skill 的全部副本`
      },
      { failure: single ? '删除失败' : undefined, dialog: deleteDialog, after: single ? undefined : clearSelection }
    )
  }

  return {
    copySource,
    copyDialog,
    copyTargets,
    copyTargetLocations,
    copying,
    batchSourceFor,
    openCopy,
    openSelectedCopy,
    openBatchCopy,
    copySkills,
    deleteSource,
    deleteDialog,
    deleting,
    confirmDelete,
    openBatchDelete,
    deleteSkills
  }
}

function createSkillImport(write: SkillWriter) {
  const importDialog = ref(false)
  const importFile = ref<File | null>(null)
  const importTargets = ref<string[]>([])
  const importing = ref(false)
  const openImport = () => {
    importFile.value = null
    importTargets.value = []
    importDialog.value = true
  }
  const importSelected = () => {
    const file = importFile.value
    if (!file) return
    return write(
      importing,
      async () => {
        const result = await skillsApi.importSkill(file.name, await fileToBase64(file), importTargets.value)
        return `已安装 ${result.name}`
      },
      { failure: '导入 Skill 失败', dialog: importDialog }
    )
  }
  return {
    importDialog,
    importFile,
    importTargets,
    importing,
    openImport,
    importSelected
  }
}

function createSkillManifestOps(write: SkillWriter, syncing: Ref<boolean>, consolidating: Ref<boolean>) {
  const syncManifest = () =>
    write(
      syncing,
      async () => {
        const {
          report: { synced, removed, skipped, errors }
        } = await skillsApi.syncSkills()
        const summary = `同步 ${synced}，清理 ${removed}，跳过 ${skipped}${errors?.length ? `，失败 ${errors.length}` : ''}`
        return { message: [summary, ...(errors ?? [])].join('\n'), type: errors?.length ? 'warning' : 'success' }
      },
      { failure: '同步 Skills 失败' }
    )

  const consolidateInstalledSkills = () =>
    write(
      consolidating,
      async () => {
        const { imported, duplicates, errors } = await skillsApi.consolidateSkills()
        const summary = imported ? `已收集 ${imported} 个新 Skill` : '没有需要收集的新 Skill'
        const skipped = duplicates ? `，跳过 ${duplicates} 个同名来源` : ''
        return {
          message: [`${summary}${skipped}`, ...(errors ?? [])].join('\n'),
          type: errors?.length ? 'warning' : 'success'
        }
      },
      { failure: '收集本机 Skill 失败' }
    )

  return { syncManifest, consolidateInstalledSkills }
}

export function createSkillsCatalog() {
  const { showToast } = useToast()
  const { copyText } = useClipboard()

  const loading = ref(false)
  const syncing = ref(false)
  const consolidating = ref(false)
  const togglingKey = ref('')
  const toggleFailure = ref<{ name: string; message: string }>()
  const error = ref('')
  const query = ref('')
  const agentFilter = ref('')
  const groupFilter = ref('')
  const aiSelectedIds = ref<string[] | null>(null)
  const locations = ref<SkillLocation[]>([])
  const skills = ref<ManagedSkill[]>([])
  const searchIndexSkills = shallowRef<ManagedSkill[]>([])
  const manifest = ref<Record<string, string[]>>({})
  const managedAgents = ref<string[]>([])
  const selectedSkill = ref<ManagedSkill | null>(null)
  const displayLanguage = ref<SkillLanguage>('zh')
  const view = createSkillsView({
    locations,
    skills,
    manifest,
    managedAgents,
    displayLanguage,
    query,
    agentFilter,
    groupFilter,
    aiSelectedIds
  })
  const { isAgentEnabled, hasProjectCopy } = view

  const reads = useLatestLoad(loading)
  const loadSkills = (options: { keepSearch?: boolean } = {}) => {
    error.value = ''
    return reads.run(
      skillsApi.getSkills,
      data => {
        locations.value = data.locations
        skills.value = data.skills
        if (!options.keepSearch || searchIndexSkills.value.length === 0) {
          searchIndexSkills.value = data.skills
        }
        manifest.value = data.manifest ?? {}
        managedAgents.value = data.managedAgents ?? []
      },
      cause => {
        error.value = cause instanceof Error ? cause.message : '加载 Skills 失败'
      }
    )
  }

  const write = createSkillWriter(loadSkills, showToast)

  const toggleSkillAgent = async (skill: ManagedSkill, agentKey: string) => {
    const skillName = skill.name
    const lockKey = `${skillName}:${agentKey}`
    if (togglingKey.value || loading.value || error.value) return
    const needsArchive = !hasProjectCopy(skillName)
    if (needsArchive && skill.readOnly) return
    const nextEnabled = !isAgentEnabled(skillName, agentKey)
    togglingKey.value = lockKey
    toggleFailure.value = undefined
    let archived = false
    try {
      if (needsArchive) {
        const archivedRes = await skillsApi.archiveSkill(skill.locationKey, skillName)
        archived = archivedRes.archived
      }
      const res = await skillsApi.toggleSkillAgent(skillName, agentKey, nextEnabled)
      manifest.value = res.manifest ?? {}
      const label = AGENT_SHORT_LABELS[agentKey] || agentKey
      const prefix = archived ? '已归档到项目并在 ' : '已在 '
      showToast(`${skillName} ${prefix}${label} ${nextEnabled ? '启用并同步' : '禁用并移除'}`, 'success')
      await loadSkills({ keepSearch: true })
    } catch (toggleError) {
      const message = toggleError instanceof Error ? toggleError.message : String(toggleError)
      toggleFailure.value = { name: skillName, message: `${AGENT_SHORT_LABELS[agentKey] || agentKey} · ${message}` }
      if (archived || (toggleError instanceof ApiError && toggleError.committed)) {
        const notice =
          toggleError instanceof ApiError && toggleError.committed
            ? `清单已写入，请核对同步结果。\n${message}`
            : `已归档到项目，但切换 Agent 失败。\n${message}`
        showToast(notice, 'warning')
        await loadSkills({ keepSearch: true })
      } else {
        showToast(message, 'error')
      }
    } finally {
      togglingKey.value = ''
    }
  }

  const { syncManifest, consolidateInstalledSkills } = createSkillManifestOps(write, syncing, consolidating)

  const filterByAgent = (locationKey: string) => {
    agentFilter.value = agentFilter.value === locationKey ? '' : locationKey
  }
  const filterByGroup = (group: string) => {
    groupFilter.value = groupFilter.value === group ? '' : group
  }

  const batch = createSkillBatchOps({ skills, visibleSkills: view.visibleSkills, write })
  const transfer = createSkillTransferOps({
    skills,
    selectedSkill,
    selectedNames: batch.selectedNames,
    clearSelection: batch.clearSelection,
    writableLocations: view.writableLocations,
    write
  })

  const copySkillPath = (path: string) => {
    void copyText(path, '路径已复制')
  }

  return {
    loading,
    syncing,
    consolidating,
    togglingKey,
    toggleFailure,
    error,
    query,
    agentFilter,
    groupFilter,
    locations,
    skills,
    searchIndexSkills,
    selectedSkill,
    displayLanguage,
    aiSelectedIds,
    ...view,
    loadSkills,
    toggleSkillAgent,
    syncManifest,
    consolidateInstalledSkills,
    filterByAgent,
    filterByGroup,
    ...batch,
    ...transfer,
    ...createSkillImport(write),
    copySkillPath
  }
}

export type SkillsCatalog = ReturnType<typeof createSkillsCatalog>
