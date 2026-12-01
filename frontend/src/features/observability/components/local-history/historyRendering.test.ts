import { describe, expect, it } from 'vitest'
import { codeTokens } from '@/features/observability/components/local-history/codeTokens'
import { diffLines } from '@/features/observability/components/local-history/diffLines'

describe('本机会话代码着色', () => {
  it.each(['javascript', 'json', 'go', 'python', 'shell', 'sql', 'html', 'unknown'])('保留 %s 原文，包括危险 HTML 和 Unicode', language => {
    const text = '<script>alert("你好😀")</script>\nconst value = 2 // comment\n# 注释'
    expect(codeTokens(text, language).map(token => token.text).join('')).toBe(text)
  })
  it('按语言识别注释，减法和自减不会吞掉后续 token', () => {
    expect(codeTokens('count-- + 2', 'js').some(token => token.kind === 'number' && token.text === '2')).toBe(true)
    expect(codeTokens('SELECT 2 -- comment', 'sql').some(token => token.kind === 'comment')).toBe(true)
    expect(codeTokens('{"name": 2}', 'json').some(token => token.kind === 'property' && token.text === '"name"')).toBe(true)
  })
  it('超长代码保持原文并限制着色节点', () => {
    const text = 'const value = 1;\n'.repeat(10000)
    expect(codeTokens(text, 'js')).toEqual([{ text, kind: 'plain' }])
  })
})

describe('记录内 diff', () => {
  it('使用 hunk 真实行号，文件头不计入增删', () => {
    const view = diffLines('--- a/demo\n+++ b/demo\n@@ -8,2 +20,2 @@\n same\n-old\n+new')
    expect(view.added).toBe(1)
    expect(view.removed).toBe(1)
    expect(view.lines.find(line => line.kind === 'remove')?.old).toBe(9)
    expect(view.lines.find(line => line.kind === 'add')?.next).toBe(21)
  })
  it('替换片段不伪造文件行号，也不将片段内容识别成文件头', () => {
    const view = diffLines(JSON.stringify({ file_path: 'demo.ts', old_string: '-- old', new_string: '++ new' }))
    expect(view.added).toBe(1)
    expect(view.removed).toBe(1)
    expect(view.lines.every(line => line.old === undefined && line.next === undefined)).toBe(true)
    expect(view.description).toContain('未记录文件行号')
  })
  it('数字 hunk 内的三重减号仍是删除内容', () => {
    const view = diffLines('@@ -4 +4 @@\n--- old\n+++ new')
    expect(view.removed).toBe(1)
    expect(view.added).toBe(1)
    expect(view.lines[1]?.old).toBe(4)
  })
  it('限制可见行数并明示截断，未知文本保留原文', () => {
    const view = diffLines('*** Begin Patch\n*** Add File: demo\n+a\n+b\n+c', 4)
    expect(view.truncated).toBe(true)
    expect(view.lines).toHaveLength(4)
    expect(view.added).toBe(2)
    expect(diffLines('plain text').lines[0]?.text).toBe('plain text')
  })
})
