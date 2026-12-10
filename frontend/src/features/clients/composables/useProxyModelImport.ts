import { runWithBusy } from '@/shared/composables/runWithBusy'
import { ref } from 'vue'
import type { ApiTab } from '@/types'
import { fetchProxyModelIds } from '@/features/clients/services/client-config'
import { importProxyModels } from '@/features/clients/utils/proxyModelImport'
import type { ProtocolDefaults } from '@/features/clients/utils/protocolDefaults'

export function useProxyModelImport(
  onSuccess: (message: string) => void,
  onError: (error: unknown, fallback: string) => void
) {
  const importing = ref(false)

  async function importModels<T>(
    kind: ApiTab,
    buildModel: (id: string, defaults: ProtocolDefaults) => T,
    replaceModels: (models: T[]) => void
  ) {
    if (importing.value) return
    return runWithBusy(importing, async () => {
      const modelIds = await fetchProxyModelIds(kind)
      const count = importProxyModels(kind, modelIds, buildModel, replaceModels)
      onSuccess('已导入本代理 ' + kind + ' 分组的 ' + count + ' 个模型（已替换原有模型）')
    }, (error) => {
      onError(error, '获取本代理模型列表失败')
    })
  }

  return { importing, importModels }
}
