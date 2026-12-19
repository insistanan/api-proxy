// @vitest-environment jsdom
import { createApp, nextTick } from 'vue'
import { expect, it, vi } from 'vitest'
import { skillsApi } from '@/api/skills'
import BuiltinSkills from '@/features/extensions/skills/components/BuiltinSkills.vue'

vi.mock('vue-router', async importOriginal => ({
  ...(await importOriginal<typeof import('vue-router')>()),
  useRouter: () => ({ push: vi.fn() })
}))
vi.mock('@/features/extensions/skills/composables/skillsPage', () => ({
  useSkillsPage: () => ({ catalog: { extraInstallLocations: [] }, rememberList: vi.fn() })
}))
vi.mock('@/shared/ui/select/Select.vue', () => ({ default: { template: '<select />' } }))
vi.mock('@/api/skills', () => ({
  skillsApi: { getBuiltinSkills: vi.fn(), installBuiltinSkill: vi.fn() }
}))

function click(label: string) {
  const button = Array.from(document.querySelectorAll('button')).find(el => el.textContent?.trim() === label)
  if (!button) throw new Error(`未找到按钮：${label}`)
  button.click()
}

it('覆盖确认框在同层的内置 Skill 列表之后渲染，取消时保留列表且不安装', async () => {
  vi.mocked(skillsApi.getBuiltinSkills).mockResolvedValue([
    {
      id: 'example',
      name: '示例技能',
      version: '1.0.0',
      installed: '',
      revision: 'test-revision',
      update: false,
      conflict: true,
      requirements: ''
    }
  ])
  const root = document.body.appendChild(document.createElement('div'))
  const app = createApp(BuiltinSkills, { disabled: false })
  try {
    app.mount(root)
    await nextTick()
    click('内置 Skill')
    await vi.waitFor(() => expect(document.body.textContent).toContain('覆盖安装'))
    click('覆盖安装')
    await vi.waitFor(() => expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(2))

    const dialogs = document.querySelectorAll('[role="dialog"]')
    expect(dialogs[0].textContent).toContain('内置 Skill')
    expect(dialogs[1].textContent).toContain('确认覆盖')
    click('取消')
    await vi.waitFor(() => expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(1))
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('内置 Skill')
    expect(skillsApi.installBuiltinSkill).not.toHaveBeenCalled()
  } finally {
    app.unmount()
    root.remove()
  }
})
