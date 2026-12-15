#!/usr/bin/env node
// PNG is the boundary: pack.py also accepts files supplied by other image tools.
import { readFile, writeFile, mkdir, access } from 'node:fs/promises'
import { resolve, dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const args = process.argv.slice(2)
function option(name, fallback) {
  const i = args.indexOf(`--${name}`)
  if (i < 0) return fallback
  if (!args[i + 1] || args[i + 1].startsWith('--')) throw new Error(`--${name} 需要值`)
  return args[i + 1]
}
if (args.includes('--help')) {
  console.log(
    'node scripts/forest-assets/generate.mjs --id usage-0|all [--config forest-assets/config.local.json] [--image reference.png] [--resume true]'
  )
  process.exit(0)
}
const manifest = JSON.parse(await readFile(join(root, 'forest-assets/manifest.json'), 'utf8'))
const id = option('id', '')
const selected = manifest.sources.filter(item => id === 'all' || item.id === id)
if (!selected.length) throw new Error('请用 --id 指定清单中的素材，或 all')
const config = JSON.parse(await readFile(resolve(root, option('config', 'forest-assets/config.local.json')), 'utf8'))
for (const key of ['url', 'key', 'model'])
  if (!config[key] || typeof config[key] !== 'string') throw new Error(`本地配置缺少 ${key}`)
const base = new URL(config.url)
if (!['http:', 'https:'].includes(base.protocol) || base.username || base.password || base.search || base.hash)
  throw new Error('url 必须是无凭据的 HTTP(S) 网关地址')
const reference = option('image', '')
const out = join(root, 'forest-assets/source')
await mkdir(out, { recursive: true })
const results = []
async function generate(item) {
  const path = join(out, `${item.id}.png`)
  try {
    await access(path)
    if (option('resume', 'false') === 'true') return { id: item.id, path, skipped: true }
    throw new Error(`${item.id} 已存在；请先人工核对，脚本不覆盖原图`)
  } catch (error) {
    if (error.code !== 'ENOENT') throw error
  }
  const description =
    item.prompt ||
    manifest.treePrompt
      .replace('{name}', item.name)
      .replace('{description}', item.description)
      .replace('{layout}', item.layout || '画面中仅有一棵完整的树。')
  const params = {
    model: config.model,
    prompt: `${manifest.stylePrompt}\n${description}`,
    size: item.size,
    output_format: 'png',
    background: 'opaque',
    quality: 'high'
  }
  let body, headers, endpoint
  if (reference) {
    const form = new FormData()
    for (const [key, value] of Object.entries(params)) form.append(key, value)
    form.append('image[]', new File([await readFile(resolve(root, reference))], 'reference.png', { type: 'image/png' }))
    body = form
    headers = { Authorization: `Bearer ${config.key}` }
    endpoint = 'edits'
  } else {
    body = JSON.stringify(params)
    headers = { Authorization: `Bearer ${config.key}`, 'Content-Type': 'application/json' }
    endpoint = 'generations'
  }
  const prefix = config.url.replace(/\/+$/, '').replace(/\/v1$/, '')
  headers['x-api-key'] = config.key
  const response = await fetch(`${prefix}/v1/images/${endpoint}`, {
    method: 'POST',
    headers,
    body,
    redirect: 'error',
    signal: AbortSignal.timeout(600000)
  })
  if (!response.ok) {
    const text = await response.text()
    // Preserve diagnostics locally without logging credentials or upstream signed URLs.
    await writeFile(join(out, `${item.id}.error.txt`), text.replaceAll(config.key, '[REDACTED]'), 'utf8')
    throw new Error(`${item.id} 生图失败 HTTP ${response.status}，详情已保存到 source/${item.id}.error.txt`)
  }
  const data = await response.json()
  if (!Array.isArray(data.data) || data.data.length !== 1)
    throw new Error(`${item.id} 生成结果数量不是 1；请核对网关，不自动重试`)
  const image = data.data[0]
  let bytes
  if (image.b64_json) bytes = Buffer.from(image.b64_json, 'base64')
  else if (image.url) {
    // Downloads never receive the gateway Authorization header.
    const download = await fetch(image.url, { signal: AbortSignal.timeout(600000) })
    if (!download.ok) throw new Error(`${item.id} 已生成，但图片下载失败 HTTP ${download.status}；不自动重试生成`)
    bytes = Buffer.from(await download.arrayBuffer())
  } else throw new Error(`${item.id} 生成结果缺少图片`)
  if (!bytes.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])))
    throw new Error(`${item.id} 返回的实际格式不是 PNG；不伪造后缀或重试`)
  await writeFile(path, bytes, { flag: 'wx' })
  return { id: item.id, path, bytes: bytes.length }
}
// Bound paid requests; no automatic retries. A failure leaves completed PNGs available.
for (let i = 0; i < selected.length; i += 2) {
  const batch = await Promise.allSettled(selected.slice(i, i + 2).map(generate))
  let failed = false
  for (const result of batch) {
    if (result.status === 'fulfilled') {
      results.push(result.value)
      console.log(JSON.stringify({ ok: true, ...result.value }))
    } else {
      failed = true
      console.error(JSON.stringify({ ok: false, error: result.reason.message }))
    }
  }
  if (failed) {
    process.exitCode = 1
    break
  }
}
