import { ref, watch } from 'vue'
import type { PluginEntry, PluginVersions } from '@/types/agent-plugins'
import { pluginsApi } from '@/features/extensions/plugins/services/plugins'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'

export function usePluginVersions(runtimeID: () => string | undefined, report: (cause: unknown) => void) {
  const versionTarget = ref<PluginEntry>(),
    versions = ref<PluginVersions>(),
    versionLoading = ref(false)
  const versionReads = useLatestLoad(versionLoading)
  function closeVersions() {
    versionReads.invalidate()
    versionTarget.value = undefined
    versions.value = undefined
  }
  function checkVersions(entry: PluginEntry) {
    closeVersions()
    versionTarget.value = entry
    return versionReads.run(
      signal => pluginsApi.versions(entry.name, runtimeID() ?? '', signal),
      result => {
        versions.value = result
      },
      report
    )
  }
  watch(runtimeID, closeVersions)
  return { versionTarget, versions, versionLoading, closeVersions, checkVersions }
}
