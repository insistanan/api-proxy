import { parseArgs } from 'node:util'
import { homedir } from 'node:os'
import { join, resolve } from 'node:path'
import { readFile, mkdir, writeFile, unlink, rename } from 'node:fs/promises'
import { randomBytes } from 'node:crypto'

const HELP = `Usage: node search.mjs providers|search|read [options]
  providers                   查看能力、研究编号、首选渠道、预算和资料保存目录
  search --query <text>       搜索；可用 --limit、--language、--domains、--from、--to
  read --url <url>            读取；可用 --format、--maxChars
  --run <id>                  同一研究串行复用同一编号；省略时创建新编号
  --channel <id>              选择支持当前操作的允许渠道
  --dir <directory>           覆盖保存资料的根目录（默认使用设置中的 saveDir）
  --project <directory>       兼容项：保存到 <directory>/temp/research/<run>/
配置：~/.api-proxy/official/web-research.json；预算计数存于同目录 runs/。
请求前扣除调用次数；请求失败也消耗次数。达到时间或次数预算时停止。
保存失败会返回 request_completed 和已取得的 data；不要把保存失败当作没有资料。
`
if (process.argv.length === 3 && process.argv[2] === '--help') {
  process.stdout.write(HELP)
  process.exit(0)
}

const folder = join(homedir(), '.api-proxy', 'official')
const options = Object.fromEntries(['query','url','channel','limit','language','domains','from','to','dir','project','run','format','maxChars']
  .map(name => [name, { type: 'string' }]))
const positive = (value, name) => {
  const n = Number(value)
  if (!Number.isSafeInteger(n) || n <= 0) throw new Error(name + ' 必须是正整数')
  return n
}

function newRunId() {
  const now = new Date()
  const pad = n => String(n).padStart(2, '0')
  const date = `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`
  return `${date}-${randomBytes(4).toString('hex')}`
}

function formatLocalTime(date = new Date()) {
  const pad = n => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function formatMarkdown(op, run, selected, body, data) {
  const lines = []
  const meta = [
    `- 时间：${formatLocalTime()}`,
    `- 研究编号：\`${run}\``,
    `- 渠道：${selected.name}（\`${selected.id}\` · \`${data.provider || selected.provider || 'unknown'}\`）`
  ]
  if (data.requestId) meta.push(`- 请求 ID：\`${data.requestId}\``)

  if (data.mode === 'raw') {
    lines.push(`# ${op === 'read' ? '原始网页读取' : '原始搜索结果'}：${body.query || body.url || ''}`, '', ...meta)
    if (data.truncated) lines.push('- 状态：内容已按上限截断')
    lines.push('', '```json', JSON.stringify(data.raw, null, 2), '```', '')
    return lines.join('\n')
  }

  if (op === 'read' && data.document) {
    const doc = data.document
    lines.push(`# ${doc.title?.trim() || doc.url || body.url}`, '', ...meta, `- 来源：${doc.url || body.url}`)
    if (doc.publishedAt) lines.push(`- 发布日期：${doc.publishedAt}`)
    lines.push(`- 格式：${doc.format || 'markdown'}${doc.truncated ? '（已按长度上限截断）' : ''}`, '', '---', '', doc.content || '', '')
    return lines.join('\n')
  }

  const results = Array.isArray(data.results) ? data.results : []
  const filters = [`数量上限 ${body.limit}`]
  if (body.language) filters.push(`语言 ${body.language}`)
  if (body.domains?.length) filters.push(`域名 ${body.domains.join(', ')}`)
  if (body.from || body.to) filters.push(`日期 ${body.from || '不限'} ~ ${body.to || '不限'}`)
  lines.push(`# 搜索：${body.query}`, '', ...meta, `- 条件：${filters.join(' · ')}`, '', `## 结果（共 ${results.length} 条）`, '')
  if (!results.length) {
    lines.push('暂无匹配结果。', '')
    return lines.join('\n')
  }
  results.forEach((hit, index) => {
    lines.push(`### ${index + 1}. ${hit.title || hit.url}`)
    lines.push(`- 链接：${hit.url}`)
    if (hit.publishedAt) lines.push(`- 发布日期：${hit.publishedAt}`)
    if (typeof hit.score === 'number') lines.push(`- 相关度：${hit.score}`)
    if (hit.snippet?.trim()) lines.push('', hit.snippet.trim())
    lines.push('')
  })
  return lines.join('\n')
}

async function request(config, path, body, timeout) {
  const response = await fetch(config.url + '/v1/search' + path, {
    method: 'POST', redirect: 'error', signal: AbortSignal.timeout(timeout),
    headers: { Authorization: 'Bearer ' + config.key, 'Content-Type': 'application/json' },
    body: JSON.stringify(body)
  })
  const data = await response.json()
  if (!response.ok || data.error) throw new Error(data.error?.message ?? data.message ?? 'HTTP ' + response.status)
  return data
}

async function consume(config, op, run) {
  if (!/^[\w-]{1,64}$/.test(run)) throw new Error('研究编号格式无效')
  const dir = join(folder, 'runs')
  await mkdir(dir, { recursive: true, mode: 0o700 })
  const file = join(dir, run + '.json')
  await writeFile(file + '.lock', '', { flag: 'wx' })
  try {
    let usage
    try { usage = JSON.parse(await readFile(file, 'utf8')) }
    catch (err) {
      if (err.code !== 'ENOENT') throw err
      usage = { started: Date.now(), search: 0, read: 0 }
    }
    const remaining = positive(config.seconds, '时间预算') * 1000 - (Date.now() - usage.started)
    if (remaining <= 0 || ++usage[op] > positive(op === 'search' ? config.searches : config.reads, '调用预算'))
      throw new Error('本轮研究预算已用完，请根据已有资料整理结论和缺口')
    await writeFile(file + '.tmp', JSON.stringify(usage), { mode: 0o600 })
    await rename(file + '.tmp', file)
    return { usage, remaining }
  } finally { await unlink(file + '.lock') }
}

function resolveSaveDir(args, cfg, run) {
  if (args.dir?.trim()) return resolve(args.dir.trim(), run)
  if (args.project?.trim()) return resolve(args.project.trim(), 'temp', 'research', run)
  if (cfg.saveDir?.trim()) return resolve(cfg.saveDir.trim(), run)
  return ''
}

async function main() {
  const { values: args, positionals } = parseArgs({ options, allowPositionals: true })
  const [op] = positionals
  if (positionals.length !== 1 || !['providers','search','read'].includes(op)) throw new Error('请选择 providers / search / read')
  const cfg = JSON.parse(await readFile(join(folder, 'web-research.json'), 'utf8'))
  if (!cfg.key || !cfg.url) throw new Error('请配置联网研究的网关连接')
  const caps = await request(cfg, '', { operation: 'capabilities' }, 15000)
  const channels = caps.channels.filter(c => !cfg.channels?.length || cfg.channels.includes(c.id))
  const run = args.run ?? newRunId()
  if (op === 'providers') return { ...caps, channels, run, mode: cfg.mode, saveSources: cfg.saveSources, saveDir: cfg.saveDir || '',
    preferred: { search: cfg.searchId, read: cfg.readId }, budget: { searches: cfg.searches, reads: cfg.reads, seconds: cfg.seconds } }
  const usable = channels.filter(c => c.capabilities.includes(op)).sort((a,b) => b.priority - a.priority || a.id.localeCompare(b.id))
  const preferred = args.channel || (op === 'search' ? cfg.searchId : cfg.readId)
  const defaultId = op === 'search' ? caps.defaultSearchId : caps.defaultReadId
  const selected = preferred ? usable.find(c => c.id === preferred) : usable.find(c => c.id === defaultId) ?? usable[0]
  if (!selected) throw new Error('没有可用于此操作的渠道，请查看 providers')
  const body = { channelId: selected.id }
  if (op === 'search') {
    if (!args.query?.trim()) throw new Error('缺少 --query')
    const language = args.language?.trim() || (selected.filters?.includes('language') ? cfg.language?.trim() : '') || undefined
    const domains = args.domains?.split(',').map(s => s.trim()).filter(Boolean)
    Object.assign(body, { query: args.query, limit: Math.min(positive(args.limit ?? cfg.limit, '结果数'), caps.maxResults, selected.maxResults || caps.maxResults),
      language, domains: domains?.length ? domains : undefined, from: args.from, to: args.to })
  } else {
    if (!args.url) throw new Error('缺少 --url')
    Object.assign(body, { url: args.url, format: args.format, maxChars: args.maxChars && positive(args.maxChars, '正文长度') })
  }
  const saveDir = cfg.saveSources ? resolveSaveDir(args, cfg, run) : ''
  if (cfg.saveSources && !saveDir) throw new Error('保存资料需在联网研究设置中配置保存目录，或指定 --dir / --project')
  const { usage, remaining } = await consume(cfg, op, run)
  const data = await request(cfg, op === 'read' ? '/read' : '', body, remaining)
  const result = { run, usage, data }
  if (cfg.saveSources) {
    const path = join(saveDir, op + '-' + usage[op] + '.md')
    try {
      await mkdir(saveDir, { recursive: true })
      await writeFile(path, formatMarkdown(op, run, selected, body, data), { flag: 'wx' })
    } catch (err) {
      throw Object.assign(new Error('研究结果已返回，但保存资料失败: ' + err.message), { result: { ...result, save_failed: true, save_path: path } })
    }
    result.path = path
  }
  return result
}

main().then(data => console.log(JSON.stringify(data))).catch(err => {
  console.error(JSON.stringify({ error: err.message, ...(err.result ? { request_completed: true, ...err.result } : {}) }))
  process.exitCode = 1
})
