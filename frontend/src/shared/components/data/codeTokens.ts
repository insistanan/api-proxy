export interface CodeToken {
  text: string
  kind: 'plain' | 'comment' | 'string' | 'number' | 'keyword' | 'property' | 'operator'
}

const aliases: Record<string, string> = {
  js: 'javascript',
  jsx: 'javascript',
  ts: 'javascript',
  tsx: 'javascript',
  typescript: 'javascript',
  py: 'python',
  sh: 'shell',
  bash: 'shell',
  zsh: 'shell',
  ps1: 'powershell',
  yml: 'yaml',
  html: 'markup',
  xml: 'markup',
  vue: 'markup',
  jsonc: 'json'
}
const supported = new Set([
  'javascript',
  'json',
  'go',
  'python',
  'shell',
  'powershell',
  'yaml',
  'sql',
  'css',
  'markup',
  'rust',
  'java',
  'c',
  'cpp'
])
const keywords = new Set(
  'abstract alias and as assert async await bool boolean break case catch chan class const continue def default defer del delete do elif else enum except export extends false False finally fn for from func function go if impl import in interface is lambda let map match namespace new nil None not null of or package pass private pub public raise range ref return select self static string struct super switch then this throw true True try type typeof undefined union use var void when while with yield'.split(
    ' '
  )
)

export function codeLanguage(value: string): string {
  const normalized = value
    .trim()
    .toLowerCase()
    .replace(/^language-/, '')
  return aliases[normalized] ?? normalized
}

// 有界词法着色，只生成文本 token；未知语言保持原文，不解释 HTML。
export function codeTokens(text: string, language: string): CodeToken[] {
  const name = codeLanguage(language)
  if (!supported.has(name) || text.length > 131072) return [{ text, kind: 'plain' }]
  const hashComment = ['python', 'shell', 'powershell', 'yaml'].includes(name)
  const slashComment = !['python', 'shell', 'powershell', 'yaml', 'sql', 'markup'].includes(name)
  const sql = name === 'sql'
  const comments =
    name === 'markup'
      ? /<!--[\s\S]*?(?:-->|$)/
      : hashComment
        ? /#[^\n]*/
        : sql
          ? /--[^\n]*|\/\*[\s\S]*?(?:\*\/|$)/
          : /\/\*[\s\S]*?(?:\*\/|$)|\/\/[^\n]*/
  const literals =
    /"(?:\\[\s\S]|[^"\\])*(?:"|$)|'(?:\\[\s\S]|[^'\\])*(?:'|$)|`(?:\\[\s\S]|[^`\\])*(?:`|$)|\b(?:0[xX][\da-fA-F]+|\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)\b|\$?[A-Za-z_][\w$]*|[{}[\]():;,<>+=!&|?*%/-]/
  const pattern = new RegExp(`${comments.source}|${literals.source}`, 'g')
  const tokens: CodeToken[] = []
  let offset = 0,
    count = 0
  for (const match of text.matchAll(pattern)) {
    if (++count > 12000) break
    const start = match.index,
      value = match[0]
    if (start > offset) tokens.push({ text: text.slice(offset, start), kind: 'plain' })
    let kind: CodeToken['kind'] = 'plain'
    if (
      (value.startsWith('<!--') && name === 'markup') ||
      (value.startsWith('/*') && (slashComment || sql)) ||
      (value.startsWith('//') && slashComment) ||
      (value.startsWith('#') && hashComment) ||
      (value.startsWith('--') && sql)
    )
      kind = 'comment'
    else if (/^["'`]/.test(value))
      kind = name === 'json' && /^\s*:/.test(text.slice(start + value.length)) ? 'property' : 'string'
    else if (/^\d/.test(value)) kind = 'number'
    else if (
      keywords.has(value) ||
      (sql &&
        /^(SELECT|FROM|WHERE|JOIN|LEFT|RIGHT|INNER|OUTER|ON|AS|AND|OR|NOT|NULL|INSERT|INTO|VALUES|UPDATE|SET|DELETE|CREATE|TABLE|INDEX|ORDER|GROUP|BY|LIMIT|OFFSET|DESC|ASC|CASE|WHEN|THEN|ELSE|END|DISTINCT|HAVING|UNION)$/i.test(
          value
        ))
    )
      kind = 'keyword'
    else if (name === 'yaml' && /^\s*:/.test(text.slice(start + value.length))) kind = 'property'
    else if (/^[{}[\]():;,<>+=!&|?*%/-]$/.test(value)) kind = 'operator'
    tokens.push({ text: value, kind })
    offset = start + value.length
  }
  if (offset < text.length) tokens.push({ text: text.slice(offset), kind: 'plain' })
  return tokens
}

export const codeTokenClasses: Record<CodeToken['kind'], string> = {
  plain: '',
  comment: 'text-muted-foreground italic',
  string: 'text-success',
  number: 'text-warning',
  keyword: 'text-primary font-medium',
  property: 'text-info',
  operator: 'text-muted-foreground'
}
