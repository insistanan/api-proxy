import type { OfficialId } from '@/types/officialSettings'

export interface OfficialSkill {
  id: OfficialId
  title: string
}

// 官方 Skill 注册表：新增官方 Skill 时只在这里登记 id 和标题，
// 设置页会自动在「官方 Skill 设置」下生成编辑区，不再新增左侧导航条目。
// 新技能如有专属偏好字段，再在 OfficialSettingsSection 中按 id 补充。
export const officialSkills: readonly OfficialSkill[] = [
  { id: 'generate-image', title: '图片生成' },
  { id: 'web-research', title: '联网研究' }
]
