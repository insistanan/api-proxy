// Skill 发现：skills.sh 搜索、远程预览与安装。
import { ref, watch } from 'vue'
import { api } from '@/api'
import type { RemoteSkillPreview, SkillSearchResult } from '@/api'
import { useToast } from '@/shared/composables/useToast'
import type { SkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'

const installCountFormatter = new Intl.NumberFormat('zh-CN', { notation: 'compact', maximumFractionDigits: 1 })
export const formatInstalls = (value: number) => installCountFormatter.format(value || 0).replace(/\s+/g, '')
export const formatBytes = (value: number) =>
  value < 1024
    ? `${value} B`
    : value < 1024 * 1024
      ? `${(value / 1024).toFixed(1)} KB`
      : `${(value / (1024 * 1024)).toFixed(1)} MB`

export function createSkillDiscovery(catalog: SkillsCatalog) {
  const { showToast } = useToast()

  let disposed = false
  let searchRevision = 0
  let inspectRevision = 0
  const discoverDialog = ref(false)
  const discoverQuery = ref('')
  const remoteResults = ref<SkillSearchResult[]>([])
  const remoteSearched = ref(false)
  const discoverError = ref('')
  const remotePreviewDialog = ref(false)
  const remotePreview = ref<RemoteSkillPreview | null>(null)
  const remoteTargets = ref<string[]>([])
  // 安装时可选分组；跨预览保留上次选择，便于连续安装同一组的技能
  const remoteGroup = ref('')
  const remoteError = ref('')
  const remoteSearching = ref(false)
  const remoteInstalling = ref(false)
  const remoteInspectingId = ref('')

  const openDiscover = () => {
    discoverDialog.value = true
    discoverError.value = ''
    remoteSearched.value = false
    remoteResults.value = []
  }

  const searchRemote = async () => {
    if (!discoverQuery.value.trim()) {
      discoverError.value = '请输入搜索关键词'
      return
    }
    const revision = ++searchRevision
    inspectRevision++
    remoteInspectingId.value = ''
    remotePreviewDialog.value = false
    remotePreview.value = null
    remoteSearching.value = true
    discoverError.value = ''
    remoteSearched.value = false
    try {
      const result = await api.searchSkills(discoverQuery.value.trim())
      if (disposed || revision !== searchRevision) return
      remoteResults.value = result.skills
      remoteSearched.value = true
    } catch (searchError) {
      if (disposed || revision !== searchRevision) return
      discoverError.value = searchError instanceof Error ? searchError.message : '搜索 Skill 失败'
    } finally {
      if (revision === searchRevision) remoteSearching.value = false
    }
  }

  const inspectRemote = async (id: string) => {
    if (remoteInstalling.value) return
    const revision = ++inspectRevision
    remoteInspectingId.value = id
    remoteError.value = ''
    try {
      const preview = await api.inspectRemoteSkill(id)
      if (disposed || revision !== inspectRevision) return
      remotePreview.value = preview
      remoteTargets.value = catalog.defaultInstallTargets()
      remotePreviewDialog.value = true
    } catch (inspectError) {
      if (disposed || revision !== inspectRevision) return
      discoverError.value = inspectError instanceof Error ? inspectError.message : '读取远程 Skill 失败'
    } finally {
      if (revision === inspectRevision) remoteInspectingId.value = ''
    }
  }

  const installRemote = async () => {
    if (remoteInstalling.value || !remotePreview.value || remoteTargets.value.length === 0) return
    const preview = remotePreview.value
    const targets = [...remoteTargets.value]
    remoteInstalling.value = true
    remoteError.value = ''
    try {
      const result = await api.installRemoteSkill(preview.id, targets, preview.commit, (remoteGroup.value || '').trim())
      showToast(`已安装 ${result.name}`, 'success')
      remotePreviewDialog.value = false
      await catalog.loadSkills()
    } catch (installError) {
      remoteError.value = installError instanceof Error ? installError.message : '远程安装失败'
    } finally {
      remoteInstalling.value = false
    }
  }

  watch(
    remotePreviewDialog,
    open => {
      if (!open) {
        inspectRevision++
        remoteInspectingId.value = ''
      }
    },
    { flush: 'sync' }
  )
  watch(
    discoverDialog,
    open => {
      if (!open) {
        searchRevision++
        inspectRevision++
        remoteSearching.value = false
        remoteInspectingId.value = ''
      }
    },
    { flush: 'sync' }
  )

  const dispose = () => {
    disposed = true
    searchRevision++
    inspectRevision++
  }

  return {
    discoverDialog,
    discoverQuery,
    discoverError,
    remoteResults,
    remoteSearched,
    remoteSearching,
    remoteInspectingId,
    remotePreviewDialog,
    remotePreview,
    remoteTargets,
    remoteGroup,
    remoteError,
    remoteInstalling,
    openDiscover,
    searchRemote,
    inspectRemote,
    installRemote,
    dispose
  }
}

export type SkillDiscovery = ReturnType<typeof createSkillDiscovery>
