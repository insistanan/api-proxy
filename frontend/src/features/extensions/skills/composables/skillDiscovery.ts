// Skill 发现：skills.sh 搜索、远程预览与安装。
import { computed, ref, watch } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import type { RemoteSkillPreview, SkillSearchResult } from '@/types'
import { skillsApi } from '@/api/skills'

import { useToast } from '@/shared/composables/useToast'
import { formatCompactNumber } from '@/shared/utils/format'
import type { SkillsCatalog } from '@/features/extensions/skills/composables/skillsCatalog'

export const formatInstalls = (value: number) => formatCompactNumber(value || 0)

export function createSkillDiscovery(catalog: SkillsCatalog) {
  const { showToast } = useToast()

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
  const inspecting = ref(false)
  const inspectingId = ref('')
  const remoteInspectingId = computed(() => (inspecting.value ? inspectingId.value : ''))
  const searchReads = useLatestLoad(remoteSearching)
  const previewReads = useLatestLoad(inspecting)

  const openDiscover = () => {
    discoverDialog.value = true
    discoverError.value = ''
    remoteSearched.value = false
    remoteResults.value = []
  }

  const searchRemote = () => {
    const query = discoverQuery.value.trim()
    if (!query) {
      discoverError.value = '请输入搜索关键词'
      return
    }
    previewReads.invalidate()
    remotePreviewDialog.value = false
    remotePreview.value = null
    discoverError.value = ''
    remoteSearched.value = false
    return searchReads.run(
      () => skillsApi.searchSkills(query),
      result => {
        remoteResults.value = result.skills
        remoteSearched.value = true
      },
      cause => {
        discoverError.value = cause instanceof Error ? cause.message : '搜索 Skill 失败'
      }
    )
  }

  const inspectRemote = (id: string) => {
    if (remoteInstalling.value) return
    inspectingId.value = id
    remoteError.value = ''
    return previewReads.run(
      () => skillsApi.inspectRemoteSkill(id),
      preview => {
        remotePreview.value = preview
        remoteTargets.value = []
        remotePreviewDialog.value = true
      },
      cause => {
        discoverError.value = cause instanceof Error ? cause.message : '读取远程 Skill 失败'
      }
    )
  }

  const installRemote = async () => {
    if (remoteInstalling.value || !remotePreview.value) return
    const preview = remotePreview.value
    const targets = [...remoteTargets.value]
    remoteInstalling.value = true
    remoteError.value = ''
    try {
      const result = await skillsApi.installRemoteSkill(
        preview.id,
        targets,
        preview.commit,
        (remoteGroup.value || '').trim()
      )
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
      if (!open) previewReads.invalidate()
    },
    { flush: 'sync' }
  )
  watch(
    discoverDialog,
    open => {
      if (!open) {
        searchReads.invalidate()
        previewReads.invalidate()
      }
    },
    { flush: 'sync' }
  )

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
    installRemote
  }
}

export type SkillDiscovery = ReturnType<typeof createSkillDiscovery>
