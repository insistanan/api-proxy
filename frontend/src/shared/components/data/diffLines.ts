export interface DiffLine {
  text: string
  kind: 'context' | 'add' | 'remove' | 'header' | 'hunk'
  old?: number
  next?: number
}
export interface DiffView {
  lines: DiffLine[]
  added: number
  removed: number
  description: string
  truncated: boolean
}

function patchText(raw: string): { text: string; snippet: boolean; path: string } {
  if (!raw.trimStart().startsWith('{')) return { text: raw, snippet: false, path: '' }
  let value: unknown
  try {
    value = JSON.parse(raw)
  } catch {
    return { text: raw, snippet: false, path: '' }
  }
  if (!value || typeof value !== 'object') return { text: raw, snippet: false, path: '' }
  const data = value as Record<string, unknown>
  for (const key of ['patch', 'diff', 'input'])
    if (typeof data[key] === 'string') return { text: data[key], snippet: false, path: '' }
  const old = data.old_string ?? data.oldText ?? data.old_text
  const next = data.new_string ?? data.newText ?? data.new_text
  const path = data.file_path ?? data.path ?? data.filePath
  if (typeof old === 'string' && typeof next === 'string') {
    const lines = (text: string, prefix: string) =>
      text
        ? text
            .split('\n')
            .map(line => prefix + line)
            .join('\n')
        : ''
    return {
      text: [lines(old, '-'), lines(next, '+')].filter(Boolean).join('\n'),
      snippet: true,
      path: typeof path === 'string' ? path : ''
    }
  }
  return { text: raw, snippet: false, path: '' }
}

// 只展示记录里的补丁或替换片段，不读取当前工作区，也不将片段位置冒充文件行号。
export function diffLines(raw: string, limit = 2000): DiffView {
  const source = patchText(raw)
  const result: DiffView = {
    lines: [],
    added: 0,
    removed: 0,
    description: source.snippet ? `替换片段${source.path ? ` · ${source.path}` : ''}（未记录文件行号）` : '记录内补丁',
    truncated: false
  }
  let old: number | undefined, next: number | undefined
  let oldRemaining = 0,
    nextRemaining = 0
  const lines = source.text.replace(/\r\n/g, '\n').split('\n')
  let patch = source.snippet
  for (const text of lines) {
    if (result.lines.length >= limit) {
      result.truncated = true
      break
    }
    const hunk = source.snippet ? null : /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(text)
    const line: DiffLine = { text, kind: 'context' }
    if (hunk) {
      old = Number(hunk[1])
      next = Number(hunk[3])
      oldRemaining = Number(hunk[2] ?? 1)
      nextRemaining = Number(hunk[4] ?? 1)
      patch = true
      line.kind = 'hunk'
    } else if (
      !source.snippet &&
      oldRemaining <= 0 &&
      nextRemaining <= 0 &&
      /^(?:diff --git |index |--- |\+\+\+ |\*\*\* (?:Begin Patch|End Patch|Add File:|Update File:|Delete File:|Move to:))/.test(
        text
      )
    ) {
      line.kind = 'header'
      patch = true
      old = undefined
      next = undefined
    } else if (!source.snippet && /^@@/.test(text)) {
      line.kind = 'hunk'
      patch = true
      old = undefined
      next = undefined
      oldRemaining = 0
      nextRemaining = 0
    } else if (patch && text.startsWith('+')) {
      line.kind = 'add'
      line.next = next
      if (next !== undefined) next++
      nextRemaining--
      result.added++
    } else if (patch && text.startsWith('-')) {
      line.kind = 'remove'
      line.old = old
      if (old !== undefined) old++
      oldRemaining--
      result.removed++
    } else if (patch && text.startsWith(' ')) {
      line.old = old
      line.next = next
      if (old !== undefined) old++
      if (next !== undefined) next++
      oldRemaining--
      nextRemaining--
    }
    result.lines.push(line)
  }
  if (!patch) result.description = '未识别为补丁，展示记录原文'
  return result
}
