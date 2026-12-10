import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { latestQuickTest, startQuickTest, stopQuickTest } from '@/features/channels/services/quick-tests'
import type { ApiTab } from '@/types/channel'
import type { QuickTestInput, QuickTestPlan, QuickTestTask } from '@/types/quick-test'

export function useQuickTestTask(channelId: () => string | undefined, protocol: () => ApiTab, mode: QuickTestPlan['mode'], enabled: () => boolean = () => true) {
  const auth = useAuthStore()
  const task = ref<QuickTestTask | null>(null)
  const pending = ref(false)
  const error = ref('')
  const running = computed(() => task.value?.status === 'running')
  const busy = computed(() => pending.value || running.value)
  let controller: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let disposed = false

  function stopViewing() { clearTimeout(timer); controller?.abort() }
  function apply(value: QuickTestTask | null) {
    task.value = value
    if (value?.status === 'running' && enabled() && !disposed) timer = setTimeout(() => { void refresh() }, 1000)
  }
  async function request(action: (signal: AbortSignal) => Promise<QuickTestTask | null>) {
    stopViewing()
    const request = new AbortController()
    controller = request
    const generation = auth.generation
    pending.value = true
    error.value = ''
    try {
      const result = await action(request.signal)
      if (!request.signal.aborted && generation === auth.generation) apply(result)
    } catch (cause) {
      if (!request.signal.aborted && generation === auth.generation) error.value = cause instanceof Error ? cause.message : String(cause)
    } finally {
      if (controller === request) pending.value = false
    }
  }
  async function refresh() {
    const id = channelId()
    if (!id || !enabled()) return
    await request(async signal => (await latestQuickTest(protocol(), id, mode, signal)).task)
  }
  async function start(model: string, inputs: QuickTestInput[]) {
    const id = channelId()
    if (!id || busy.value) return
    await request(signal => startQuickTest({ protocol: protocol(), channelId: id, mode, model, inputs }, signal))
  }
  async function stop() {
    const current = task.value
    if (!current || pending.value) return
    await request(signal => stopQuickTest(current, signal))
  }
  watch([channelId, protocol, enabled, () => auth.generation], () => {
    stopViewing()
    task.value = null
    pending.value = false
    error.value = ''
    if (enabled()) void refresh()
  }, { immediate: true })
  onBeforeUnmount(() => { disposed = true; stopViewing() })
  return { task, running, pending, busy, error, start, stop, refresh }
}
