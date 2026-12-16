import { runWithBusy } from '@/shared/composables/runWithBusy'
import { ref } from 'vue'
import type { ApiTab } from '@/types'
import { fetchProxyModelIds } from '@/features/clients/services/client-config'
import { importProxyModels } from '@/features/clients/utils/proxyModelImport'
import type { ProtocolDefaults } from '@/features/clients/utils/protocolDefaults'
import { useToast } from '@/shared/composables/useToast'

export function useProxyModelImport(
  onSuccess?: (message: string) => void,
  onError?: (error: unknown, fallback: string) => void
) {
  const { showToast } = useToast()
  const reportSuccess = onSuccess ?? ((message: string) => showToast(message, 'success'))
  const reportError =
    onError ??
    ((error: unknown, fallback: string) => showToast(error instanceof Error ? error.message : fallback, 'error'))
  const importing = ref(false)

  async function importModels<T>(
    provider: { models?: T[] } | null,
    kind: ApiTab | null,
    buildModel: (id: string, defaults: ProtocolDefaults) => T
  ) {
    if (importing.value || !provider || !kind) return
    return runWithBusy(
      importing,
      async () => {
        const modelIds = await fetchProxyModelIds(kind)
        // 写回发起导入时的草稿，避免请求期间切换选择后覆盖另一家供应商。
        const count = importProxyModels(kind, modelIds, buildModel, models => {
          provider.models = models
        })
        reportSuccess('已导入本代理 ' + kind + ' 分组的 ' + count + ' 个模型（已替换原有模型）')
      },
      error => {
        reportError(error, '获取本代理模型列表失败')
      }
    )
  }

  return { importing, importModels }
}
