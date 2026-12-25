// 日志存储状态与清理：维护期间删除过正文或行时清空详情缓存；清理成功后由 reset 重置会话状态。
import { ref, shallowRef } from 'vue'
import { observabilityApi } from '@/api/observability'
import type { LogStorageStatus } from '@/types/logs'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { errorMessage } from '@/shared/utils/errors'

export function createLogStorage(clearDetailCache: () => void, reset: () => void) {
  const storage = shallowRef<LogStorageStatus | null>(null)
  const storageLoading = ref(false)
  const storageError = ref('')
  const purging = ref(false)
  const compactionError = ref('')
  const storageReads = useLatestLoad(storageLoading)

  function loadStorageStatus() {
    return storageReads.run(
      observabilityApi.getLogStorageStatus,
      next => {
        if (
          storage.value &&
          (next.maintenance.expiredBodies !== storage.value.maintenance.expiredBodies ||
            next.maintenance.deletedRows !== storage.value.maintenance.deletedRows)
        ) {
          clearDetailCache()
        }
        storage.value = next
        storageError.value = ''
      },
      cause => {
        storageError.value = errorMessage(cause, '读取日志存储状态失败')
      }
    )
  }

  async function purgeLogs(scope: Parameters<typeof observabilityApi.purgeLogs>[0]) {
    if (purging.value) throw new Error('日志正在清理，请等待完成。')
    purging.value = true
    try {
      const { success, purged } = await observabilityApi.purgeLogs(scope)
      if (!success) throw new Error('日志清理未完成，请刷新存储状态。')
      reset()
      compactionError.value = purged.compactionError || ''
      return purged.deletedAppLogs + purged.deletedTrafficLogs + purged.deletedRequestLogs
    } finally {
      purging.value = false
      void loadStorageStatus()
    }
  }

  async function retryCompaction() {
    if (purging.value) return
    try {
      await purgeLogs({ scope: 'compact' })
    } catch (error) {
      compactionError.value = errorMessage(error, '压缩失败')
    }
  }

  return {
    storage,
    storageLoading,
    storageError,
    purging,
    compactionError,
    loadStorageStatus,
    purgeLogs,
    retryCompaction
  }
}
