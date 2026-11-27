// 装配 Skills 页各状态管理器，供视图与弹窗组件共享。
import { inject, onMounted, onUnmounted, provide, type InjectionKey } from 'vue'
import { refreshSkillTranslation } from '@/features/extensions/skills/composables/translationBatch'
import { createTranslationCatalog, type TranslationCatalog } from '@/features/extensions/skills/composables/translationCatalog'
import { createSkillsCatalog, type SkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'
import { createSkillTranslation, type SkillTranslation } from '@/features/extensions/skills/composables/skillTranslation'
import { createSkillDiscovery, type SkillDiscovery } from '@/features/extensions/skills/composables/skillDiscovery'
import {
  createSkillBatchTranslation,
  type SkillBatchTranslation
} from '@/features/extensions/skills/composables/skillBatchTranslation'

export type SkillsPage = {
  channels: TranslationCatalog
  catalog: SkillsCatalog
  translation: SkillTranslation
  discovery: SkillDiscovery
  batch: SkillBatchTranslation
}

const skillsPageKey: InjectionKey<SkillsPage> = Symbol('skills-page')

export function provideSkillsPage(): SkillsPage {
  const channels = createTranslationCatalog()
  const catalog = createSkillsCatalog(channels)
  const translation = createSkillTranslation(channels, catalog)
  const discovery = createSkillDiscovery(catalog)
  const batch = createSkillBatchTranslation(channels, catalog)
  provide(skillsPageKey, { channels, catalog, translation, discovery, batch })

  onMounted(() => {
    void catalog.loadSkills()
    void refreshSkillTranslation()
  })
  onUnmounted(() => {
    channels.dispose()
    translation.dispose()
    discovery.dispose()
  })

  return { channels, catalog, translation, discovery, batch }
}

export function useSkillsPage(): SkillsPage {
  const page = inject(skillsPageKey)
  if (!page) throw new Error('useSkillsPage 必须在 provideSkillsPage 所在视图之下使用')
  return page
}
