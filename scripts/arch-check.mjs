// 架构边界检查：前端按解析后的真实路径校验分层方向，并检测静态运行时循环依赖；
// 后端边界由 backend-go/arch_test.go 守卫，这里一并运行，便于门禁单独调用。
// 跨业务出口也按真实路径检查；ESLint 负责语法、未使用绑定与 UI 规则。
// 用法：node scripts/arch-check.mjs [--frontend-only | --backend-only]
import { spawnSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import process from 'node:process'

const repoRoot = fs.realpathSync(path.resolve(import.meta.dirname, '..'))
const srcRoot = path.join(repoRoot, 'frontend', 'src')
const onlyFrontend = process.argv.includes('--frontend-only')
const onlyBackend = process.argv.includes('--backend-only')

// 受限层可依赖的层；未列出的 app、router 与入口文件负责装配，不受限制。
// types 不依赖业务；shared 不依赖 features、app 或业务 API 门面；
// api 提供领域入口；业务不依赖聚合兼容入口，跨模块编排放 app。
const ALLOWED_LAYERS = {
  types: ['types'],
  shared: ['shared', 'types'],
  api: ['api', 'shared', 'types'],
  features: ['features', 'api', 'shared', 'types', 'router']
}

// features 层只能从 shared/services/http 导入错误辅助与控制台模型流代理，管理 API 必须走 api/<领域>。
const DIRECT_ADMIN_HTTP_IMPORT = /^\s*import\s*\{([^}]*)\}\s*from\s*['"]@\/shared\/services\/http['"]/gm
const FORBIDDEN_FEATURE_HTTP_EXPORTS = new Set([
  'apiRequest',
  'apiJSON',
  'apiEndpoint',
  'apiJSONEndpoint',
  'apiDownload',
  'apiReadResponse',
  'apiStreamRequest'
])

const STATIC_IMPORT = /^\s*(import|export)\s+(type\s+)?[^'"]*?\bfrom\s*['"]([^'"]+)['"]|^\s*import\s*['"]([^'"]+)['"]/gm
const DYNAMIC_IMPORT = /\bimport\(\s*['"]([^'"]+)['"]\s*\)/g

const rel = file => path.relative(srcRoot, file).split(path.sep).join('/')
const layerOf = file => {
  const first = rel(file).split('/')[0]
  return first in ALLOWED_LAYERS || ['app', 'router', 'styles'].includes(first) ? first : 'entry'
}

function listSources(dir) {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap(entry => {
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) return listSources(full)
    return /\.(ts|vue)$/.test(entry.name) && !entry.name.endsWith('.d.ts') ? [full] : []
  })
}

function resolveImport(from, spec) {
  let base
  if (spec.startsWith('@/')) base = path.join(srcRoot, spec.slice(2))
  else if (spec.startsWith('.')) base = path.resolve(path.dirname(from), spec)
  else return null
  for (const candidate of [base, `${base}.ts`, `${base}.vue`, path.join(base, 'index.ts')]) {
    if (fs.existsSync(candidate) && fs.statSync(candidate).isFile()) return fs.realpathSync(candidate)
  }
  return { unresolved: spec }
}

// extensions 下有独立 views 的扩展是业务模块，components 属于父模块内部。
function featureRoots() {
  const directories = dir =>
    fs
      .readdirSync(dir, { withFileTypes: true })
      .filter(entry => entry.isDirectory())
      .map(entry => path.join(dir, entry.name))
  const root = path.join(srcRoot, 'features')
  const extensions = directories(path.join(root, 'extensions')).filter(dir => fs.existsSync(path.join(dir, 'views')))
  return [...directories(root), ...extensions].sort((a, b) => b.length - a.length)
}

function checkFrontend() {
  const problems = []
  const runtimeGraph = new Map()
  const roots = featureRoots()
  const featureOf = file => roots.find(root => file.startsWith(`${root}${path.sep}`))
  for (const file of listSources(srcRoot)) {
    // vitest 只收集 testExample/frontend 下的测试，放在 src 里会被静默跳过。
    if (/\.(test|spec)\.ts$/.test(file)) {
      problems.push(`[测试位置] frontend/src/${rel(file)} 应移到 testExample/frontend/${rel(file)}`)
    }
    const text = fs.readFileSync(file, 'utf8')
    const imports = []
    for (const m of text.matchAll(STATIC_IMPORT)) {
      const spec = m[3] ?? m[4]
      // `import type` 与 `export type` 在编译后消失，不构成运行时循环。
      imports.push({ spec, runtime: !m[2] })
    }
    for (const m of text.matchAll(DYNAMIC_IMPORT)) imports.push({ spec: m[1], runtime: false })

    const runtimeDeps = []
    const fromLayer = layerOf(file)
    if (fromLayer === 'features' || fromLayer === 'app') {
      for (const m of text.matchAll(DIRECT_ADMIN_HTTP_IMPORT)) {
        const names = m[1]
          .split(',')
          .map(part =>
            part
              .trim()
              .replace(/^type\s+/, '')
              .split(/\s+as\s+/)[0]
              ?.trim()
          )
          .filter(Boolean)
        const forbidden = names.filter(name => FORBIDDEN_FEATURE_HTTP_EXPORTS.has(name))
        if (forbidden.length > 0) {
          problems.push(
            `[API 归属] ${rel(file)} 不得直接从 shared/services/http 导入管理请求函数（${forbidden.join(', ')}），应通过 api/<领域> 调用`
          )
        }
      }
    }
    for (const { spec, runtime } of imports) {
      const target = resolveImport(file, spec)
      if (target === null) continue
      if (typeof target === 'object') {
        // 仅校验 .ts/.vue 源码；资源与样式导入交给 Vite 构建报错。
        if (!/\.(css|svg|png|jpe?g|json|woff2?)$/.test(target.unresolved.split('?')[0])) {
          problems.push(`[无法解析] ${rel(file)} 引用了 ${target.unresolved}`)
        }
        continue
      }
      if (!/\.(ts|vue)$/.test(target)) continue
      // 按解析后的路径检查，别名、相对路径和显式 index.ts 都不能绕过。
      if (fromLayer !== 'api' && rel(target) === 'api/index.ts') {
        problems.push(`[API 归属] ${rel(file)} 应引用 api/<领域>；契约类型直接引用 types`)
      }
      const fromFeature = featureOf(file)
      const toFeature = featureOf(target)
      if (fromFeature && toFeature && fromFeature !== toFeature && target !== path.join(toFeature, 'index.ts')) {
        problems.push(`[业务出口] ${rel(file)} 应通过 ${rel(path.join(toFeature, 'index.ts'))} 引用 ${rel(target)}`)
      }
      const toLayer = layerOf(target)
      const allowed = ALLOWED_LAYERS[fromLayer]
      if (allowed && !allowed.includes(toLayer)) {
        problems.push(`[分层] ${rel(file)}（${fromLayer}）不得依赖 ${rel(target)}（${toLayer}）`)
      }
      if (runtime) runtimeDeps.push(target)
    }
    runtimeGraph.set(file, runtimeDeps)
  }
  for (const cycle of findCycles(runtimeGraph)) {
    problems.push(`[循环依赖] ${cycle.map(rel).join(' -> ')}`)
  }
  return { problems, files: runtimeGraph.size }
}

// Tarjan 强连通分量；每个分量给出一条可读的闭环路径。
function findCycles(graph) {
  let counter = 0
  const index = new Map()
  const low = new Map()
  const stack = []
  const onStack = new Set()
  const cycles = []
  const visit = node => {
    index.set(node, counter)
    low.set(node, counter)
    counter++
    stack.push(node)
    onStack.add(node)
    for (const next of graph.get(node) ?? []) {
      if (!graph.has(next)) continue
      if (!index.has(next)) {
        visit(next)
        low.set(node, Math.min(low.get(node), low.get(next)))
      } else if (onStack.has(next)) {
        low.set(node, Math.min(low.get(node), index.get(next)))
      }
    }
    if (low.get(node) !== index.get(node)) return
    const component = new Set()
    let member
    do {
      member = stack.pop()
      onStack.delete(member)
      component.add(member)
    } while (member !== node)
    const selfLoop = (graph.get(node) ?? []).includes(node)
    if (component.size > 1 || selfLoop) cycles.push(cyclePath(graph, node, component))
  }
  for (const node of graph.keys()) if (!index.has(node)) visit(node)
  return cycles
}

function cyclePath(graph, start, component) {
  const previous = new Map([[start, null]])
  const queue = [start]
  while (queue.length) {
    const node = queue.shift()
    for (const next of graph.get(node) ?? []) {
      if (next === start) {
        const route = [start]
        for (let cursor = node; cursor !== start; cursor = previous.get(cursor)) route.splice(1, 0, cursor)
        return [...route, start]
      }
      if (component.has(next) && !previous.has(next)) {
        previous.set(next, node)
        queue.push(next)
      }
    }
  }
  return [...component, start]
}

let failed = false
if (!onlyBackend) {
  const { problems, files } = checkFrontend()
  if (problems.length) {
    failed = true
    console.error(`[arch] 前端架构边界违规 ${problems.length} 处：\n  ${problems.join('\n  ')}`)
  } else {
    console.log(`[arch] 前端分层与循环依赖检查通过（${files} 个源码文件）`)
  }
}
if (!onlyFrontend) {
  const result = spawnSync('go', ['test', '-count=1', '-run', '^TestArchitectureBoundaries$', '.'], {
    cwd: path.join(repoRoot, 'backend-go'),
    encoding: 'utf8'
  })
  if (result.error) throw result.error
  if (result.status !== 0) {
    failed = true
    console.error(`[arch] 后端架构边界（backend-go/arch_test.go）失败：\n${result.stdout}${result.stderr}`)
  } else {
    console.log('[arch] 后端架构边界检查通过（backend-go/arch_test.go）')
  }
}
process.exitCode = failed ? 1 : 0
