import { parseArgs } from 'node:util'
import { homedir } from 'node:os'
import { join, resolve } from 'node:path'
import { readFile, mkdir, writeFile, unlink, rename, stat } from 'node:fs/promises'
import { randomBytes } from 'node:crypto'

const HELP = `Usage: node search.mjs providers|search|read [options]
  providers                     查看可用渠道能力、研究编号、首选渠道、预算和资料保存目录
  search --query <text>         搜索；可用 --limit、--depth、--topic、--timeRange、--language、
                                --domains、--excludeDomains、--from、--to、--original
  read --url <url> [--url ...]  读取网页正文（可重复 --url 批量并发读取）；
                                可用 --format、--maxChars、--readDepth
  --run <id>                    同一研究复用同一编号（支持并发调用）；省略时创建新编号
  --channel <id>                指定支持当前操作的允许渠道
  --dir <directory>             覆盖保存资料的根目录（默认使用设置中的 saveDir）
  --project <directory>         兼容项：保存到 <directory>/temp/research/<run>/
连接配置：~/.api-proxy/official/connection.json（兼容旧版 web-research.json）；
业务设置实时拉取自网关 /v1/official-skills/web-research/config；预算计数存于 runs/。
请求前扣除调用次数；请求失败也消耗次数。达到时间或次数预算时停止。
保存失败会返回 request_completed 和已取得的 data；不要把保存失败当作没有资料。
`
if (process.argv.length === 3 && process.argv[2] === '--help') {
  process.stdout.write(HELP)
  process.exit(0)
}

const folder = join(homedir(), '.api-proxy', 'official')
const connectionFile = join(folder, 'connection.json')
const legacyConfigFile = join(folder, 'web-research.json')
const capsCacheFile = join(folder, 'runs', '_caps-cache.json')
const CAPS_TTL_MS = 60_000
const LOCK_RETRY_MS = 30
const LOCK_TIMEOUT_MS = 8_000
const LOCK_STALE_MS = 30_000
const DEFAULT_BUSINESS = {
  mode: 'standard',
  language: '',
  searchId: '',
  readId: '',
  channels: [],
  limit: 5,
  searches: 8,
  reads: 8,
  seconds: 180,
  saveSources: false,
}

const options = {
  query: { type: 'string' },
  url: { type: 'string', multiple: true },
  channel: { type: 'string' },
  limit: { type: 'string' },
  language: { type: 'string' },
  domains: { type: 'string' },
  excludeDomains: { type: 'string' },
  from: { type: 'string' },
  to: { type: 'string' },
  depth: { type: 'string' },
  topic: { type: 'string' },
  timeRange: { type: 'string' },
  original: { type: 'string' },
  dir: { type: 'string' },
  project: { type: 'string' },
  run: { type: 'string' },
  format: { type: 'string' },
  maxChars: { type: 'string' },
  readDepth: { type: 'string' },
}

const positive = (value, name) => {
  const n = Number(value)
  if (!Number.isSafeInteger(n) || n <= 0) throw new Error(name + ' 必须是正整数')
  return n
}

const sleep = ms => new Promise(r => setTimeout(r, ms))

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

async function readJsonOptional(filePath) {
  try {
    return { found: true, data: JSON.parse(await readFile(filePath, 'utf8')) }
  } catch (err) {
    if (err && err.code === 'ENOENT') return { found: false, data: null }
    throw new Error(`读取 ${filePath} 失败: ${err.message}`)
  }
}

async function fetchGatewayConfig(url, key, allowLegacyFallback) {
  let response
  try {
    response = await fetch(url + '/v1/official-skills/web-research/config', {
      method: 'GET',
      redirect: 'error',
      signal: AbortSignal.timeout(10_000),
      headers: { Authorization: 'Bearer ' + key },
    })
  } catch (err) {
    throw new Error(`拉取联网研究配置失败：${err.message}`)
  }
  if (response.status === 404 && allowLegacyFallback) return null
  let data = null
  try {
    data = await response.json()
  } catch {}
  if (!response.ok) {
    const detail = data?.error?.message ?? data?.error ?? data?.message ?? `HTTP ${response.status}`
    throw new Error(`拉取联网研究配置失败（HTTP ${response.status}）：${detail}`)
  }
  if (!data || typeof data !== 'object') {
    throw new Error('网关返回的联网研究配置格式无效')
  }
  return data
}

async function loadConfig() {
  const connRes = await readJsonOptional(connectionFile)
  const legacyRes = connRes.found ? { found: false, data: null } : await readJsonOptional(legacyConfigFile)
  if (!connRes.found && !legacyRes.found) {
    throw new Error(`未找到内置技能连接文件，请先在 API Proxy 设置页保存内置 Skill 设置（${connectionFile}）`)
  }
  const local = connRes.found ? connRes.data : legacyRes.data
  const url = String(local?.url ?? '').trim().replace(/\/+$/, '').replace(/\/v1$/, '')
  const key = String(local?.key ?? '').trim()
  if (!url || !key) throw new Error('请配置联网研究的网关连接（缺少 url 或 key）')
  const remote = await fetchGatewayConfig(url, key, !connRes.found)
  const merged = { ...DEFAULT_BUSINESS, ...(local || {}), ...(remote || {}) }
  return {
    ...merged,
    url,
    key,
    saveDir: String(local?.saveDir ?? '').trim(),
  }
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
    if (body.readDepth) lines.push(`- 提取深度：${body.readDepth}`)
    lines.push(`- 格式：${doc.format || 'markdown'}${doc.truncated ? '（已按长度上限截断）' : ''}`, '', '---', '', doc.content || '', '')
    return lines.join('\n')
  }

  const results = Array.isArray(data.results) ? data.results : []
  const filters = [`数量上限 ${body.limit}`]
  if (body.depth) filters.push(`深度 ${body.depth}`)
  if (body.topic) filters.push(`主题 ${body.topic}`)
  if (body.timeRange) filters.push(`近 ${body.timeRange}`)
  if (body.language) filters.push(`语言 ${body.language}`)
  if (body.domains?.length) filters.push(`限定域名 ${body.domains.join(', ')}`)
  if (body.excludeDomains?.length) filters.push(`排除域名 ${body.excludeDomains.join(', ')}`)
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

async function getCapabilities(cfg, forceRefresh) {
  if (!forceRefresh) {
    try {
      const cached = JSON.parse(await readFile(capsCacheFile, 'utf8'))
      if (cached && cached.url === cfg.url && Date.now() - cached.fetchedAt < CAPS_TTL_MS && cached.caps) {
        return cached.caps
      }
    } catch {}
  }
  const caps = await request(cfg, '', { operation: 'capabilities' }, 15_000)
  try {
    await mkdir(join(folder, 'runs'), { recursive: true, mode: 0o700 })
    const tmp = capsCacheFile + '.' + randomBytes(4).toString('hex') + '.tmp'
    await writeFile(tmp, JSON.stringify({ url: cfg.url, fetchedAt: Date.now(), caps }), { mode: 0o600 })
    await rename(tmp, capsCacheFile)
  } catch {}
  return caps
}

async function acquireLock(lockPath) {
  const deadline = Date.now() + LOCK_TIMEOUT_MS
  while (true) {
    try {
      await writeFile(lockPath, String(process.pid), { flag: 'wx', mode: 0o600 })
      return
    } catch (err) {
      if (err.code !== 'EEXIST') throw err
      try {
        const info = await stat(lockPath)
        if (Date.now() - info.mtimeMs > LOCK_STALE_MS) {
          await unlink(lockPath).catch(() => {})
          continue
        }
      } catch (statErr) {
        if (statErr.code === 'ENOENT') continue
      }
      if (Date.now() >= deadline) {
        throw new Error('等待并发研究锁超时，请稍后重试')
      }
      await sleep(LOCK_RETRY_MS + Math.floor(Math.random() * 25))
    }
  }
}

async function consume(config, op, run, count = 1) {
  if (!/^[\w-]{1,64}$/.test(run)) throw new Error('研究编号格式无效')
  const dir = join(folder, 'runs')
  await mkdir(dir, { recursive: true, mode: 0o700 })
  const file = join(dir, run + '.json')
  const lockPath = file + '.lock'
  await acquireLock(lockPath)
  try {
    let usage
    try { usage = JSON.parse(await readFile(file, 'utf8')) }
    catch (err) {
      if (err.code !== 'ENOENT') throw err
      usage = { started: Date.now(), search: 0, read: 0 }
    }
    const maxBudget = positive(op === 'search' ? config.searches : config.reads, '调用预算')
    const remaining = positive(config.seconds, '时间预算') * 1000 - (Date.now() - usage.started)
    if (remaining <= 0) {
      throw new Error('本轮研究时间预算已用完，请根据已有资料整理结论和缺口')
    }
    const startIndex = usage[op] + 1
    if (usage[op] + count > maxBudget) {
      const left = Math.max(0, maxBudget - usage[op])
      throw new Error(
        left > 0
          ? `本轮研究 ${op} 剩余次数仅 ${left} 次（请求需要 ${count} 次），请减少条数或直接整理已有资料`
          : '本轮研究预算已用完，请根据已有资料整理结论和缺口'
      )
    }
    usage[op] += count
    const tmp = file + '.' + randomBytes(4).toString('hex') + '.tmp'
    await writeFile(tmp, JSON.stringify(usage), { mode: 0o600 })
    await rename(tmp, file)
    return { usage, startIndex, remaining }
  } finally {
    await unlink(lockPath).catch(() => {})
  }
}

function resolveSaveDir(args, cfg, run) {
  if (args.dir?.trim()) return resolve(args.dir.trim(), run)
  if (args.project?.trim()) return resolve(args.project.trim(), 'temp', 'research', run)
  if (cfg.saveDir?.trim()) return resolve(cfg.saveDir.trim(), run)
  return ''
}

function splitCsv(raw) {
  if (!raw) return []
  return raw.split(',').map(s => s.trim()).filter(Boolean)
}

function parseUrls(rawList) {
  if (!Array.isArray(rawList) || rawList.length === 0) return []
  const urls = []
  for (const item of rawList) {
    const u = String(item).trim()
    if (u && !urls.includes(u)) urls.push(u)
  }
  return urls
}

async function saveSourceFile(saveDir, filename, markdown) {
  const path = join(saveDir, filename)
  await mkdir(saveDir, { recursive: true })
  await writeFile(path, markdown, { flag: 'wx' })
  return path
}

async function main() {
  const { values: args, positionals } = parseArgs({ options, allowPositionals: true })
  const [op] = positionals
  if (positionals.length !== 1 || !['providers', 'search', 'read'].includes(op)) {
    throw new Error('请选择 providers / search / read')
  }
  const cfg = await loadConfig()
  const caps = await getCapabilities(cfg, op === 'providers')
  const channels = caps.channels.filter(c => !cfg.channels?.length || cfg.channels.includes(c.id))
  const run = args.run ?? newRunId()
  if (op === 'providers') {
    return {
      ...caps,
      channels,
      run,
      mode: cfg.mode,
      saveSources: cfg.saveSources,
      saveDir: cfg.saveDir || '',
      preferred: { search: cfg.searchId, read: cfg.readId },
      budget: { searches: cfg.searches, reads: cfg.reads, seconds: cfg.seconds },
    }
  }

  const usable = channels.filter(c => c.capabilities.includes(op)).sort((a, b) => b.priority - a.priority || a.id.localeCompare(b.id))
  const preferred = args.channel || (op === 'search' ? cfg.searchId : cfg.readId)
  const defaultId = op === 'search' ? caps.defaultSearchId : caps.defaultReadId
  const selected = preferred ? usable.find(c => c.id === preferred) : usable.find(c => c.id === defaultId) ?? usable[0]
  if (!selected) throw new Error('没有可用于此操作的渠道，请查看 providers')

  const saveDir = cfg.saveSources ? resolveSaveDir(args, cfg, run) : ''
  if (cfg.saveSources && !saveDir) throw new Error('保存资料需在联网研究设置中配置保存目录，或指定 --dir / --project')

  if (op === 'search') {
    if (!args.query?.trim()) throw new Error('缺少 --query')
    const filters = selected.filters || []
    const language = args.language?.trim() || (filters.includes('language') ? cfg.language?.trim() : '') || undefined
    const domains = splitCsv(args.domains)
    const excludeDomains = splitCsv(args.excludeDomains)
    const body = {
      channelId: selected.id,
      query: args.query,
      limit: Math.min(positive(args.limit ?? cfg.limit, '结果数'), caps.maxResults, selected.maxResults || caps.maxResults),
      language,
      domains: domains.length ? domains : undefined,
      excludeDomains: excludeDomains.length ? excludeDomains : undefined,
      from: args.from?.trim() || undefined,
      to: args.to?.trim() || undefined,
      depth: args.depth?.trim() || undefined,
      topic: args.topic?.trim() || undefined,
      timeRange: args.timeRange?.trim() || undefined,
      originalQuestion: args.original?.trim() || undefined,
    }
    const { usage, startIndex, remaining } = await consume(cfg, 'search', run, 1)
    const data = await request(cfg, '', body, remaining)
    const result = { run, usage, data }
    if (cfg.saveSources) {
      const filename = `search-${startIndex}.md`
      try {
        result.path = await saveSourceFile(saveDir, filename, formatMarkdown('search', run, selected, body, data))
      } catch (err) {
        throw Object.assign(new Error('研究结果已返回，但保存资料失败: ' + err.message), {
          result: { ...result, save_failed: true, save_path: join(saveDir, filename) },
        })
      }
    }
    return result
  }

  // read（单篇或并发批量）
  const urls = parseUrls(args.url)
  if (!urls.length) throw new Error('缺少 --url')
  const maxChars = args.maxChars ? positive(args.maxChars, '正文长度') : undefined
  const readDepth = args.readDepth?.trim() || undefined
  const format = args.format?.trim() || undefined
  const { usage, startIndex, remaining } = await consume(cfg, 'read', run, urls.length)

  if (urls.length === 1) {
    const body = { channelId: selected.id, url: urls[0], format, maxChars, readDepth }
    const data = await request(cfg, '/read', body, remaining)
    const result = { run, usage, data }
    if (cfg.saveSources) {
      const filename = `read-${startIndex}.md`
      try {
        result.path = await saveSourceFile(saveDir, filename, formatMarkdown('read', run, selected, body, data))
      } catch (err) {
        throw Object.assign(new Error('研究结果已返回，但保存资料失败: ' + err.message), {
          result: { ...result, save_failed: true, save_path: join(saveDir, filename) },
        })
      }
    }
    return result
  }

  // 批量并发读取：单篇失败不中断其他页面，返回 items 逐条状态。
  const items = await Promise.all(
    urls.map(async (url, idx) => {
      const body = { channelId: selected.id, url, format, maxChars, readDepth }
      const fileIndex = startIndex + idx
      try {
        const data = await request(cfg, '/read', body, remaining)
        const entry = { ok: true, url, data }
        if (cfg.saveSources) {
          const filename = `read-${fileIndex}.md`
          try {
            entry.path = await saveSourceFile(saveDir, filename, formatMarkdown('read', run, selected, body, data))
          } catch (saveErr) {
            entry.save_failed = true
            entry.save_path = join(saveDir, filename)
            entry.save_error = saveErr.message
          }
        }
        return entry
      } catch (err) {
        return { ok: false, url, error: err.message }
      }
    })
  )
  return { run, usage, items }
}

main().then(data => console.log(JSON.stringify(data))).catch(err => {
  console.error(JSON.stringify({ error: err.message, ...(err.result ? { request_completed: true, ...err.result } : {}) }))
  process.exitCode = 1
})
