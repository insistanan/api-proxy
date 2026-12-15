import { computed, onMounted, ref, shallowRef } from 'vue'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useToast } from '@/shared/composables/useToast'

export const clientSettingsReloadNotice = '配置已写入，请点击刷新核对；刷新成功后才能继续编辑或保存。'
export type ClientSaveResult = 'blocked' | 'failed' | 'saved' | 'committed'

interface ClientConfigOptions<T> {
  read: () => Promise<T>
  apply: (settings: T) => void
  draft: () => unknown
  otherBusy: () => boolean
  loadError: string
  reloadOnCommitted?: boolean
  reloadWarning?: (error: unknown) => string
}

export function useClientConfig<T>(options: ClientConfigOptions<T>) {
  const settings = shallowRef<T | null>(null)
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')
  const busy = computed(() => loading.value || saving.value || options.otherBusy())
  const { showToast } = useToast()
  const { dirty, markSaved } = useDraftSnapshot(options.draft)
  const reloadRequired = ref(false)

  async function reload(mode: 'load' | 'save' | 'refresh'): Promise<boolean> {
    const reloadWarning = mode === 'save' ? options.reloadWarning : undefined
    if (!reloadWarning) {
      loading.value = true
      if (mode !== 'refresh') error.value = ''
    }
    try {
      const loaded = await options.read()
      settings.value = loaded
      if (mode !== 'refresh' || !dirty.value) {
        options.apply(loaded)
        markSaved()
      }
      reloadRequired.value = false
      return true
    } catch (cause) {
      if (mode !== 'load') reloadRequired.value = true
      if (mode === 'refresh') showToast('已写入，重新读取配置失败。' + apiErrorText(cause), 'warning')
      else if (reloadWarning) showToast(reloadWarning(cause), 'warning')
      else error.value = cause instanceof Error ? cause.message : options.loadError
      return false
    } finally {
      if (!reloadWarning) loading.value = false
    }
  }

  async function load() {
    if (!busy.value) await reload('load')
  }

  // 子面板写入后保留未提交的连接草稿，阻止旧修订再次写入。
  function refresh(): Promise<boolean> {
    return reload('refresh')
  }

  async function save(write: (current: T) => Promise<string | void>): Promise<ClientSaveResult> {
    const current = settings.value
    if (busy.value || reloadRequired.value || current === null) return 'blocked'
    saving.value = true
    try {
      const message = await write(current)
      if (message) showToast(message, 'success')
      markSaved()
      return (await reload('save')) ? 'saved' : 'committed'
    } catch (cause) {
      const committed = cause instanceof ApiError && cause.committed === true
      if (committed) {
        reloadRequired.value = true
        markSaved()
      }
      showToast(apiErrorText(cause), committed ? 'warning' : 'error')
      if (committed && options.reloadOnCommitted) await reload('save')
      return committed ? 'committed' : 'failed'
    } finally {
      saving.value = false
    }
  }

  onMounted(load)
  return { settings, loading, saving, error, busy, dirty, reloadRequired, load, refresh, save }
}
