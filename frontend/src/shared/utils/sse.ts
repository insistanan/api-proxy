/** 按空行交付完整 SSE 事件，取消与异常关闭不会伪装成正常结束。 */
export async function readSSEStream<T>(
  response: Response,
  onData: (data: T) => void,
  options?: { signal?: AbortSignal; stopWhen?: (data: T) => boolean; maxEventBytes?: number }
): Promise<{ doneMarker: boolean }> {
  if (!response.body) throw new Error('流式响应缺少正文')
  const maxEventBytes = options?.maxEventBytes ?? 8 * 1024 * 1024
  if (!Number.isSafeInteger(maxEventBytes) || maxEventBytes <= 0) throw new Error('SSE 事件大小限制必须为正整数')
  const reader = response.body.getReader()
  const decoder = new TextDecoder('utf-8', { fatal: true })
  let eventBytes = 0
  let pendingCR = false
  let buffer = ''
  let data: string[] = []
  let doneMarker = false
  const failures: unknown[] = []
  let cancellation: Promise<void> | undefined
  // 取消与正常收尾等待同一个结果，避免异步取消错误在函数返回后才到达。
  const cancel = () =>
    (cancellation ??= reader.cancel(options?.signal?.reason).catch(error => {
      failures.push(error)
    }))
  const abort = () => {
    void cancel()
  }
  options?.signal?.addEventListener('abort', abort, { once: true })

  function line(value: string): boolean {
    if (value === '') {
      if (!data.length) return false
      const payload = data.join('\n')
      data = []
      if (payload === '[DONE]') {
        doneMarker = true
        return true
      }
      let parsed: T
      try {
        parsed = JSON.parse(payload) as T
      } catch {
        throw new Error('SSE 事件不是有效的 JSON')
      }
      onData(parsed)
      // 消费者可能在回调中切换会话或取消，不能继续分派同一分片中的旧事件。
      options?.signal?.throwIfAborted()
      return options?.stopWhen?.(parsed) ?? false
    }
    if (value.startsWith(':')) return false
    const colon = value.indexOf(':')
    const field = colon < 0 ? value : value.slice(0, colon)
    let content = colon < 0 ? '' : value.slice(colon + 1)
    if (content.startsWith(' ')) content = content.slice(1)
    if (field === 'data') data.push(content)
    return false
  }
  function charge(bytes: number) {
    eventBytes += bytes
    if (eventBytes > maxEventBytes) throw new Error(`SSE 事件超过 ${maxEventBytes} 字节上限`)
  }
  function endLine(): boolean {
    if (!buffer) eventBytes = 0
    const stopped = line(buffer)
    buffer = ''
    return stopped
  }
  // CR/LF 不会出现在 UTF-8 多字节序列内，只扫描新到的字节，不重复搜索已解码的长行。
  function consume(chunk: Uint8Array): boolean {
    if (!chunk.length) return false
    let start = 0
    if (pendingCR) {
      pendingCR = false
      if (chunk[0] === 10) {
        start = 1
        charge(1)
      }
      if (endLine()) return true
    }
    for (let i = start; i < chunk.length; i++) {
      if (chunk[i] !== 13 && chunk[i] !== 10) continue
      charge(i + 1 - start)
      buffer += decoder.decode(chunk.subarray(start, i + 1), { stream: true }).slice(0, -1)
      if (chunk[i] === 13) {
        if (i + 1 === chunk.length) {
          pendingCR = true
          return false
        }
        if (chunk[i + 1] === 10) {
          i++
          charge(1)
        }
      }
      if (endLine()) return true
      start = i + 1
    }
    if (start < chunk.length) {
      charge(chunk.length - start)
      buffer += decoder.decode(chunk.subarray(start), { stream: true })
    }
    return false
  }
  try {
    options?.signal?.throwIfAborted()
    while (true) {
      const { done, value } = await reader.read()
      options?.signal?.throwIfAborted()
      if (done) {
        buffer += decoder.decode()
        if (pendingCR) endLine()
        if (buffer || data.length) throw new Error('SSE 在完整事件结束前关闭')
        break
      }
      if (consume(value)) break
    }
  } catch (error) {
    failures.unshift(error)
  } finally {
    options?.signal?.removeEventListener('abort', abort)
    try {
      await cancel()
    } finally {
      reader.releaseLock()
    }
  }
  if (failures.length > 1)
    throw Object.assign(new Error('读取流失败，取消流时也发生错误'), { cause: failures[0], cleanupError: failures[1] })
  if (failures.length) throw failures[0]
  return { doneMarker }
}
