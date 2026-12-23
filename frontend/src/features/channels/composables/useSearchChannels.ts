import { onScopeDispose, ref, shallowRef, watch } from 'vue'
import { searchApi } from '@/api/search'
import { requiresSettingsReload } from '@/api/settings'
import { newSearchChannel } from '@/features/channels/utils/searchProviders'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useToast } from '@/shared/composables/useToast'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { SearchChannel, SearchChannelActivity, SearchConfig } from '@/types/search'

// 仅列表可见时轮询；编辑、离页和认证切换均使未完成的读取失效。
function useSearchActivity(source: () => SearchConfig | undefined) {
  const activityMap = shallowRef<Record<string, SearchChannelActivity>>({})
  const activityError = ref('')
  const now = ref(Date.now())
  const request = useLatestLoad()
  let poll: ReturnType<typeof setTimeout> | undefined
  let followup: ReturnType<typeof setTimeout> | undefined

  function stop() {
    clearTimeout(poll)
    clearTimeout(followup)
    request.invalidate()
  }
  function schedule() {
    const active = Object.values(activityMap.value).some(
      item => item.running > 0 || (item.segments?.[item.segments.length - 1]?.requestCount ?? 0) > 0
    )
    poll = setTimeout(refresh, active ? 2000 : 6000)
  }
  function refresh() {
    if (document.hidden || !source()) return
    clearTimeout(poll)
    void request.run(
      searchApi.getActivity,
      response => {
        activityMap.value = response.channels
        activityError.value = ''
        now.value = Date.now()
        schedule()
      },
      cause => {
        activityError.value = apiErrorText(cause)
        schedule()
      }
    )
  }
  function refreshAfterTest() {
    if (document.hidden || !source()) return
    refresh()
    clearTimeout(followup)
    followup = setTimeout(refresh, 400)
  }
  function update() {
    stop()
    refresh()
  }
  watch(source, update, { flush: 'sync' })
  document.addEventListener('visibilitychange', update)
  onScopeDispose(() => {
    document.removeEventListener('visibilitychange', update)
    stop()
  })
  return { activityMap, activityError, now, refreshAfterTest }
}

export function useSearchChannels() {
  const session = useAuthStore().requestSignal
  const config = shallowRef<SearchConfig>()
  const draft = ref<SearchChannel>()
  const testing = shallowRef<SearchChannel | null>(null)
  const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
  const { askConfirm, dialog, cancelConfirm } = useConfirm()
  const { showToast } = useToast()
  const saving = ref(false)
  const loading = ref(false)
  const reloadRequired = ref(false)
  const error = ref('')
  const request = useLatestLoad(loading)
  const activity = useSearchActivity(() => (draft.value || !config.value?.channels.length ? undefined : config.value))
  let disposed = false

  function apply(saved: SearchConfig) {
    config.value = saved
    if (!saved.channels.length) {
      activity.activityMap.value = {}
      activity.activityError.value = ''
    }
    reloadRequired.value = false
    reset()
  }
  function load() {
    if (disposed || loading.value || saving.value) return
    return request.run(searchApi.getConfig, apply, cause => {
      error.value = apiErrorText(cause)
    })
  }
  function requestReload() {
    if (!dirty.value) return load()
    askConfirm({
      title: '重新加载搜索渠道',
      confirmText: '放弃并重载',
      message: '重新加载成功后将清除当前渠道草稿，使用服务器上的搜索配置。',
      action: load
    })
  }
  function reset() {
    draft.value = undefined
    if (!reloadRequired.value) error.value = ''
    markSaved()
  }
  function edit(channel?: SearchChannel) {
    if (!config.value || saving.value || reloadRequired.value) return
    error.value = ''
    draft.value = channel ? structuredClone(channel) : newSearchChannel()
    markSaved()
  }
  function cancel() {
    if (saving.value || loading.value) return
    if (!dirty.value) return reset()
    askConfirm({ message: '确定放弃当前渠道的修改？', confirmText: '放弃修改', action: reset })
  }

  async function save(channels: SearchChannel[]) {
    if (!config.value || saving.value || reloadRequired.value) return
    saving.value = true
    error.value = ''
    try {
      const saved = await searchApi.saveConfig({ ...config.value, channels })
      if (disposed) return
      apply(saved)
      showToast('搜索渠道已更新', 'success')
    } catch (cause) {
      if (disposed) return
      const conflict = cause instanceof ApiError && cause.status === 409 && !cause.committed
      reloadRequired.value = conflict || requiresSettingsReload(cause)
      if (conflict) error.value = '搜索配置已在别处修改。请核对草稿后重新加载。'
      else if (reloadRequired.value && !(cause instanceof ApiError && cause.committed))
        error.value = `写入结果未确认，请重新加载搜索渠道：${apiErrorText(cause)}`
      else error.value = apiErrorText(cause)
      showToast(error.value, reloadRequired.value ? 'warning' : 'error')
    } finally {
      saving.value = false
    }
  }
  function replace(channel: SearchChannel) {
    if (!config.value) return
    const next = [...config.value.channels]
    const index = next.findIndex(item => item.id === channel.id)
    if (index < 0) next.push(channel)
    else next[index] = channel
    return save(next)
  }
  function saveDraft() {
    if (draft.value) return replace(draft.value)
  }
  function remove(channel: SearchChannel) {
    askConfirm({
      message: `删除搜索渠道“${channel.name}”及其连接配置？此操作不可撤销。`,
      confirmText: '删除',
      action: () => config.value && save(config.value.channels.filter(item => item.id !== channel.id))
    })
  }

  function endSession() {
    disposed = true
    request.invalidate()
    cancelConfirm()
    saving.value = false
    reloadRequired.value = false
    config.value = undefined
    draft.value = undefined
    markSaved()
    testing.value = null
    activity.activityMap.value = {}
    activity.activityError.value = ''
    error.value = ''
  }
  session.addEventListener('abort', endSession, { once: true })
  onScopeDispose(() => {
    session.removeEventListener('abort', endSession)
    endSession()
  })
  return {
    config,
    draft,
    testing,
    dirty,
    dialog,
    saving,
    loading,
    reloadRequired,
    error,
    load,
    requestReload,
    edit,
    cancel,
    replace,
    saveDraft,
    remove,
    ...activity
  }
}
