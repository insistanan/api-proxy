import { defineStore } from 'pinia'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError } from '@/shared/services/http'
import { ref, watch } from 'vue'
import { freeChannelsApi, type FreeChannelsConfig } from '@/features/channels/services/free-channels'

function requireSnapshot(snapshot: FreeChannelsConfig) {
  if (!Array.isArray(snapshot?.kilo?.models) || !snapshot.kilo.models.length) {
    throw new Error('未收到完整的免费模型清单')
  }
  return snapshot
}

// 四个协议入口共用这份已保存配置，禁止在协议页复制并独立修改。
export const useFreeChannelsStore = defineStore('freeChannels', () => {
  const config = ref<FreeChannelsConfig | null>(null)
  const busy = ref(false)
  const reloadRequired = ref(false)
  let revision = 0
  const auth = useAuthStore()
  watch(
    () => auth.generation,
    () => {
      revision++
      config.value = null
      busy.value = false
      reloadRequired.value = false
    },
    { flush: 'sync' }
  )

  async function refresh() {
    const current = ++revision
    const snapshot = requireSnapshot(await freeChannelsApi.get())
    if (current === revision) {
      config.value = snapshot
      reloadRequired.value = false
    }
  }

  async function update(action: () => Promise<FreeChannelsConfig>) {
    if (busy.value) throw new Error('免费分组正在更新，请稍候')
    if (reloadRequired.value) throw new Error('请先刷新免费分组配置')
    const generation = auth.generation
    busy.value = true
    ++revision
    try {
      const snapshot = requireSnapshot(await action())
      if (generation !== auth.generation) return
      config.value = snapshot
    } catch (cause) {
      if (generation === auth.generation) {
        reloadRequired.value =
          !(cause instanceof ApiError) || !!cause.committed || cause.status === 409 || cause.code === 'INVALID_RESPONSE'
      }
      throw cause
    } finally {
      if (generation === auth.generation) {
        ++revision
        busy.value = false
      }
    }
  }

  async function setModelOrder(models: string[], automatic = false) {
    const current = config.value?.kilo
    if (!current) throw new Error('请先加载免费分组')
    await update(() => freeChannelsApi.setModelOrder(current, models, automatic))
  }

  return {
    config,
    setModelOrder,
    busy,
    reloadRequired,
    refresh,
    setBranchConcurrency: (limit: number) => update(() => freeChannelsApi.setBranchConcurrency(limit)),
    setEnabled: (enabled: boolean) => update(() => freeChannelsApi.setEnabled(enabled)),
    syncModels: () => update(freeChannelsApi.syncModels)
  }
})
