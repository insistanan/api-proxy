import { computed, onMounted, ref, shallowRef } from 'vue'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useToast } from '@/shared/composables/useToast'

export const clientSettingsReloadNotice = '配置已写入，请点击刷新核对；刷新成功后才能继续编辑或保存。'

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

  async function reload(afterSave: boolean): Promise<boolean> {
    const reloadWarning = afterSave ? options.reloadWarning : undefined
    if (!reloadWarning) {
      loading.value = true
      error.value = ''
    }
    try {
      const loaded = await options.read()
      settings.value = loaded
      options.apply(loaded)
      markSaved()
      reloadRequired.value = false
      return true
    } catch (cause) {
      if (afterSave) reloadRequired.value = true
      if (reloadWarning) showToast(reloadWarning(cause), 'warning')
      else error.value = cause instanceof Error ? cause.message : options.loadError
      return false
    } finally {
      if (!reloadWarning) loading.value = false
    }
  }

  async function load() {
    if (!busy.value) await reload(false)
  }

  // 子面板写入后保留未提交的连接草稿，阻止旧修订再次写入。
  async function refresh(): Promise<boolean> {
    loading.value = true
    try {
      const loaded = await options.read()
      settings.value = loaded
      if (!dirty.value) {
        options.apply(loaded)
        markSaved()
      }
      reloadRequired.value = false
      return true
    } catch (cause) {
      reloadRequired.value = true
      showToast('已写入，重新读取配置失败。' + apiErrorText(cause), 'warning')
      return false
    } finally {
      loading.value = false
    }
  }

  async function save(write: (current: T) => Promise<string | void>): Promise<boolean> {
    const current = settings.value
    if (busy.value || reloadRequired.value || current === null) return false
    saving.value = true
    try {
      const message = await write(current)
      if (message) showToast(message, 'success')
      markSaved()
      return await reload(true)
    } catch (cause) {
      const committed = cause instanceof ApiError && cause.committed === true
      if (committed) {
        reloadRequired.value = true
        markSaved()
      }
      showToast(apiErrorText(cause), committed ? 'warning' : 'error')
      if (committed && options.reloadOnCommitted) await reload(true)
      return false
    } finally {
      saving.value = false
    }
  }

  onMounted(load)
  return { settings, loading, saving, error, busy, dirty, reloadRequired, load, refresh, save }
}
