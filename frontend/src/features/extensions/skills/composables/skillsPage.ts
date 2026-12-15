// 装配 Skills 页各状态管理器，供视图与弹窗组件共享。
import { inject, nextTick, onMounted, onUnmounted, provide, type InjectionKey } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { refreshSkillTranslation } from '@/features/extensions/skills/composables/translationBatch'
import {
  createTranslationCatalog,
  type TranslationCatalog
} from '@/features/extensions/skills/composables/translationCatalog'
import { createSkillsCatalog, type SkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'
import {
  createSkillTranslation,
  type SkillTranslation
} from '@/features/extensions/skills/composables/skillTranslation'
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
  refresh: () => Promise<void>
  rememberList: () => void
}

const returns = new WeakMap<
  AbortSignal,
  {
    query: string
    agent: string
    group: string
    page: number
    top: number
  }
>()

const skillsPageKey: InjectionKey<SkillsPage> = Symbol('skills-page')

export function provideSkillsPage(): SkillsPage {
  const channels = createTranslationCatalog()
  const catalog = createSkillsCatalog()
  const translation = createSkillTranslation(channels, catalog)
  const discovery = createSkillDiscovery(catalog)
  const batch = createSkillBatchTranslation(channels, catalog)
  const refresh = async () => {
    await Promise.all([
      catalog.loadSkills(),
      channels.loadTranslationChannels(),
      channels.loadTranslationAvailability()
    ])
  }
  const session = useAuthStore().requestSignal
  let active = true
  const rememberList = () => {
    returns.set(session, {
      query: catalog.query.value,
      agent: catalog.agentFilter.value,
      group: catalog.groupFilter.value,
      page: catalog.skillsPage.value,
      top: document.querySelector('.skills-table')?.scrollTop ?? 0
    })
  }
  provide(skillsPageKey, { channels, catalog, translation, discovery, batch, refresh, rememberList })

  onMounted(() => {
    const previous = returns.get(session)
    returns.delete(session)
    if (previous) {
      catalog.query.value = previous.query
      catalog.agentFilter.value = previous.agent
      catalog.groupFilter.value = previous.group
    }
    void refresh().then(async () => {
      if (!active || !previous || session.aborted || catalog.error.value) return
      if (
        catalog.query.value !== previous.query ||
        catalog.agentFilter.value !== previous.agent ||
        catalog.groupFilter.value !== previous.group ||
        catalog.skillsPage.value !== 1
      )
        return
      catalog.skillsPage.value = Math.min(previous.page, catalog.skillsPageCount.value)
      await nextTick()
      if (!active || session.aborted) return
      const table = document.querySelector('.skills-table')
      if (table) table.scrollTop = previous.top
    })
    void refreshSkillTranslation()
  })
  onUnmounted(() => {
    active = false
    channels.dispose()
    translation.dispose()
  })

  return { channels, catalog, translation, discovery, batch, refresh, rememberList }
}

export function useSkillsPage(): SkillsPage {
  const page = inject(skillsPageKey)
  if (!page) throw new Error('useSkillsPage 必须在 provideSkillsPage 所在视图之下使用')
  return page
}
