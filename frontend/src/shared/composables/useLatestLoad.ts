import { onScopeDispose, type Ref } from 'vue'

// Only the newest read may update a view; writes can invalidate outstanding reads before applying their result.
export function useLatestLoad(loading?: Ref<boolean>) {
  let active: AbortController | undefined
  let pending = 0
  let disposed = false
  onScopeDispose(() => {
    disposed = true
    invalidate(false)
  }, true)

  function invalidate(resetLoading = true) {
    active?.abort()
    active = undefined
    if (resetLoading && loading) loading.value = false
  }

  async function run<T>(
    read: (signal: AbortSignal) => Promise<T>,
    apply: (value: T, signal: AbortSignal) => void | Promise<void>,
    fail: (cause: unknown) => void,
    silent = false
  ) {
    if (disposed) return
    invalidate(false)
    active = new AbortController()
    const { signal } = active
    pending++
    if (!silent && loading) loading.value = true
    try {
      const result = await read(signal)
      if (!signal.aborted) {
        const applied = apply(result, signal)
        if (applied) await applied
      }
    } catch (cause) {
      if (!signal.aborted) fail(cause)
    } finally {
      pending--
      if (!signal.aborted && loading) loading.value = false
    }
  }

  return { run, invalidate, inFlight: () => pending > 0 }
}
