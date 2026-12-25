import { errorMessage } from '@/shared/utils/errors'
import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'
import { probeURL, type URLProbeResult } from '@/api/channels'
import { sortURLsByLatency } from '@/features/channels/services/url-latency'

export function useURLLatency(form: ChannelFormState, urls: Ref<string[]>, writeUrls: (values: string[]) => void) {
  const results = ref<Record<string, URLProbeResult>>({})
  const pending = ref<string[]>([])
  const running = ref(false)
  const notice = ref('')
  const enabledURLs = computed(() => [
    ...new Set(urls.value.map(url => url.trim()).filter(url => url && !form.disabledBaseUrls.includes(url)))
  ])
  let active: AbortController | undefined
  const invalidate = () => {
    active?.abort()
    active = undefined
    results.value = {}
    pending.value = []
    running.value = false
    notice.value = ''
  }
  watch(
    () =>
      JSON.stringify([
        urls.value.map(url => url.trim()).sort(),
        [...form.disabledBaseUrls].sort(),
        form.proxyMode,
        form.proxyUrl,
        form.insecureSkipVerify,
        form.useFullUrl
      ]),
    invalidate,
    { flush: 'sync' }
  )
  onScopeDispose(invalidate)

  async function measure(address?: string) {
    if (running.value) return
    const targets = address === undefined ? [...enabledURLs.value] : [address.trim()]
    if (!targets.length || targets.some(url => !enabledURLs.value.includes(url))) return
    const controller = new AbortController()
    active = controller
    running.value = true
    notice.value = ''
    pending.value = [...targets]
    for (const url of targets) delete results.value[url]
    const queue = [...targets]
    const worker = async () => {
      while (queue.length && !controller.signal.aborted) {
        const url = queue.shift()!
        try {
          const result = await probeURL(url, form, controller.signal)
          if (active === controller) results.value[url] = result
        } catch (error) {
          if (active === controller)
            results.value[url] = {
              reachable: false,
              latencyMs: 0,
              statusCode: 0,
              error: errorMessage(error, '测速请求失败')
            }
        } finally {
          if (active === controller) pending.value = pending.value.filter(value => value !== url)
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(4, targets.length) }, worker))
    if (active !== controller) return
    running.value = false
    active = undefined
    if (address === undefined && targets.some(url => results.value[url]?.reachable)) {
      writeUrls(sortURLsByLatency(urls.value, form.disabledBaseUrls, results.value))
      notice.value = '已按延迟从低到高调整地址优先级，保存渠道后生效。'
    } else if (address === undefined) {
      notice.value = '所有地址均测速失败，保留原优先级。'
    }
  }

  return { results, pending, running, notice, enabledURLs, measure, invalidate }
}
