import { parseArgs } from 'node:util'
import { homedir } from 'node:os'
import { join, resolve } from 'node:path'
import { readFile, mkdir, writeFile, unlink, rename } from 'node:fs/promises'
import { randomUUID } from 'node:crypto'

const folder = join(homedir(), '.api-proxy', 'official')
const options = Object.fromEntries(['query','url','channel','limit','language','domains','from','to','project','run','format','maxChars']
  .map(name => [name, { type: 'string' }]))
const positive = (value, name) => {
  const n = Number(value)
  if (!Number.isSafeInteger(n) || n <= 0) throw new Error(name + ' 必须是正整数')
  return n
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

async function main() {
  const { values: args, positionals } = parseArgs({ options, allowPositionals: true })
  const [op] = positionals
  if (positionals.length !== 1 || !['providers','search','read'].includes(op)) throw new Error('请选择 providers / search / read')
  const cfg = JSON.parse(await readFile(join(folder, 'web-research.json'), 'utf8'))
  if (!cfg.key || !cfg.url) throw new Error('请配置联网研究的网关连接')
  const caps = await request(cfg, '', { operation: 'capabilities' }, 15000)
  const channels = caps.channels.filter(c => !cfg.channels?.length || cfg.channels.includes(c.id))
  const run = args.run ?? randomUUID()
  if (op === 'providers') return { ...caps, channels, run, mode: cfg.mode, saveSources: cfg.saveSources,
    preferred: { search: cfg.searchId, read: cfg.readId }, budget: { searches: cfg.searches, reads: cfg.reads, seconds: cfg.seconds } }
  const usable = channels.filter(c => c.capabilities.includes(op)).sort((a,b) => b.priority - a.priority || a.id.localeCompare(b.id))
  const preferred = args.channel || (op === 'search' ? cfg.searchId : cfg.readId)
  const defaultId = op === 'search' ? caps.defaultSearchId : caps.defaultReadId
  const selected = preferred ? usable.find(c => c.id === preferred) : usable.find(c => c.id === defaultId) ?? usable[0]
  if (!selected) throw new Error('没有可用于此操作的渠道，请查看 providers')
  const body = { channelId: selected.id }
  if (op === 'search') {
    if (!args.query?.trim()) throw new Error('缺少 --query')
    Object.assign(body, { query: args.query, limit: Math.min(positive(args.limit ?? cfg.limit, '结果数'), caps.maxResults, selected.maxResults || caps.maxResults),
      language: args.language || cfg.language || undefined, domains: args.domains?.split(','), from: args.from, to: args.to })
  } else {
    if (!args.url) throw new Error('缺少 --url')
    Object.assign(body, { url: args.url, format: args.format, maxChars: args.maxChars && positive(args.maxChars, '正文长度') })
  }
  if (cfg.saveSources && !args.project) throw new Error('保存资料需指定 --project')
  const { usage, remaining } = await consume(cfg, op, run)
  const data = await request(cfg, op === 'read' ? '/read' : '', body, remaining)
  const result = { run, usage, data }
  if (cfg.saveSources) {
    const dir = resolve(args.project, 'temp', 'research', run)
    await mkdir(dir, { recursive: true })
    result.path = join(dir, op + '-' + usage[op] + '.json')
    await writeFile(result.path, JSON.stringify({ body, data }, null, 2), { flag: 'wx' })
  }
  return result
}

main().then(data => console.log(JSON.stringify(data))).catch(err => {
  console.error(JSON.stringify({ error: err.message }))
  process.exitCode = 1
})
