import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { effectScope } from 'vue'
import { skillsApi } from '@/api/skills'
import { createSkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'
import type { ManagedSkill, SkillLocation } from '@/types'

const locations: SkillLocation[] = [
  {
    key: 'project',
    agent: '项目 Skills 目录',
    path: '/app/skills',
    sourceType: 'project',
    readOnly: false,
    exists: true
  },
  {
    key: 'claude-code',
    agent: 'Claude Code 用户目录',
    path: '/home/.claude/skills',
    sourceType: 'user',
    readOnly: false,
    exists: true
  },
  {
    key: 'codex',
    agent: 'Codex 用户目录',
    path: '/home/.codex/skills',
    sourceType: 'user',
    readOnly: false,
    exists: true
  },
  {
    key: 'codex-system',
    agent: 'Codex 内置 Skill',
    path: '/home/.codex/skills/.system',
    sourceType: 'codex-system',
    readOnly: true,
    exists: true
  }
]

const makeSkill = (locationKey: string, name: string, overrides: Partial<ManagedSkill> = {}): ManagedSkill => {
  const loc = locations.find(item => item.key === locationKey)!
  return {
    locationKey,
    agent: loc.agent,
    name,
    description: `${name} desc`,
    path: `${loc.path}/${name}`,
    size: 100,
    modifiedAt: '2026-01-01T00:00:00Z',
    valid: true,
    sourceType: loc.sourceType,
    readOnly: loc.readOnly,
    ...overrides
  }
}

describe('createSkillsCatalog', () => {
  let pinia: ReturnType<typeof createPinia>
  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
  })
  afterEach(() => {
    disposePinia(pinia)
    setActivePinia(undefined)
    vi.restoreAllMocks()
  })

  it('启用或停用 Agent 后合并列表按名称稳定排序，不跳回第一页开头', async () => {
    const names = Array.from({ length: 35 }, (_, i) => `skill-${String(i + 1).padStart(2, '0')}`)
    const initialSkills: ManagedSkill[] = [
      makeSkill('claude-code', 'skill-01'),
      ...names.map(name => makeSkill('project', name))
    ]
    const updatedSkills: ManagedSkill[] = [
      makeSkill('claude-code', 'skill-01'),
      makeSkill('claude-code', 'skill-34'),
      ...names.map(name => makeSkill('project', name))
    ]
    const getSkills = vi
      .spyOn(skillsApi, 'getSkills')
      .mockResolvedValueOnce({
        locations,
        skills: initialSkills,
        manifest: { 'skill-01': ['claude-code'] },
        managedAgents: ['claude-code', 'codex']
      })
      .mockResolvedValueOnce({
        locations,
        skills: updatedSkills,
        manifest: { 'skill-01': ['claude-code'], 'skill-34': ['claude-code'] },
        managedAgents: ['claude-code', 'codex']
      })
    const toggle = vi.spyOn(skillsApi, 'toggleSkillAgent').mockResolvedValue({
      success: true,
      manifest: { 'skill-01': ['claude-code'], 'skill-34': ['claude-code'] }
    })

    const scope = effectScope()
    try {
      const catalog = scope.run(() => createSkillsCatalog())!
      await catalog.loadSkills()
      catalog.skillsPage.value = 2
      const beforeNames = catalog.visibleSkills.value.map(item => item.name)
      expect(beforeNames).toEqual(['skill-31', 'skill-32', 'skill-33', 'skill-34', 'skill-35'])

      const target = catalog.visibleSkills.value.find(item => item.name === 'skill-34')!
      await catalog.toggleSkillAgent(target, 'claude-code')

      expect(toggle).toHaveBeenCalledWith('skill-34', 'claude-code', true)
      expect(getSkills).toHaveBeenCalledTimes(2)
      expect(catalog.skillsPage.value).toBe(2)
      expect(catalog.visibleSkills.value.map(item => item.name)).toEqual(beforeNames)
      expect(catalog.isAgentEnabled('skill-34', 'claude-code')).toBe(true)
    } finally {
      scope.stop()
    }
  })

  it('搜索仅命中非项目副本时仍优先展示项目副本并允许管理 Agent，且切换后不重置搜索索引输入', async () => {
    const initialSkills: ManagedSkill[] = [
      makeSkill('claude-code', 'tavily-search'),
      makeSkill('project', 'tavily-search'),
      makeSkill('claude-code', 'local-only'),
      makeSkill('codex-system', 'builtin-only')
    ]
    const afterArchiveSkills: ManagedSkill[] = [
      ...initialSkills,
      makeSkill('project', 'local-only'),
      makeSkill('codex', 'local-only')
    ]
    vi.spyOn(skillsApi, 'getSkills')
      .mockResolvedValueOnce({
        locations,
        skills: initialSkills,
        manifest: {},
        managedAgents: ['claude-code', 'codex']
      })
      .mockResolvedValueOnce({
        locations,
        skills: afterArchiveSkills,
        manifest: { 'local-only': ['codex'] },
        managedAgents: ['claude-code', 'codex']
      })
    const archive = vi.spyOn(skillsApi, 'archiveSkill').mockResolvedValue({ archived: true })
    const toggle = vi.spyOn(skillsApi, 'toggleSkillAgent').mockResolvedValue({
      success: true,
      manifest: { 'local-only': ['codex'] }
    })

    const scope = effectScope()
    try {
      const catalog = scope.run(() => createSkillsCatalog())!
      await catalog.loadSkills()
      const snapshotRef = catalog.searchIndexSkills.value

      // 模拟 AI 搜索只返回了 claude-code 副本 ID
      catalog.aiSelectedIds.value = ['claude-code:tavily-search', 'claude-code:local-only', 'codex-system:builtin-only']
      expect(catalog.filteredSkills.value.map(item => `${item.locationKey}:${item.name}`)).toEqual([
        'project:tavily-search',
        'claude-code:local-only',
        'codex-system:builtin-only'
      ])
      expect(catalog.canManageAgents(catalog.filteredSkills.value[0]!)).toBe(true)
      expect(catalog.canManageAgents(catalog.filteredSkills.value[1]!)).toBe(true)
      expect(catalog.canManageAgents(catalog.filteredSkills.value[2]!)).toBe(false)

      // 仅存在于用户目录的 Skill 启用 Agent 时先归档再切换，并保留当前搜索结果与索引快照
      await catalog.toggleSkillAgent(catalog.filteredSkills.value[1]!, 'codex')
      expect(archive).toHaveBeenCalledWith('claude-code', 'local-only')
      expect(toggle).toHaveBeenCalledWith('local-only', 'codex', true)
      expect(catalog.searchIndexSkills.value).toBe(snapshotRef)
      expect(catalog.aiSelectedIds.value).toEqual([
        'claude-code:tavily-search',
        'claude-code:local-only',
        'codex-system:builtin-only'
      ])
      expect(catalog.filteredSkills.value[1]).toMatchObject({ locationKey: 'project', name: 'local-only' })
    } finally {
      scope.stop()
    }
  })
})
