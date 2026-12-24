// 增量测试：按 git 改动反向追踪受影响的测试，并合并 testExample/tiers.json 中的核心护栏。
// Go 侧用 go list 的包依赖图找出依赖改动包的测试包；前端交给 vitest related 按模块图追踪。
// 改公共核心（被测试包依赖数达到 fanInThreshold）、依赖或测试配置时该侧升级全量；
// 只改文档等不影响测试的文件时跳过测试。
// 用法：node scripts/affected-tests.mjs [--base <ref>] [--only go|frontend] [--short] [--no-guard] [--dry-run]
//   --base    额外对比 <ref>...HEAD 的提交差异（PR 用目标分支）；始终包含工作区、暂存区与未跟踪文件。
//   --short   给 go test 传 -short，跳过 testing.Short() 标记的慢测试。
//   --files   用逗号分隔的仓库相对路径代替 git 改动，用于排查判定结果。
import { spawnSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import process from 'node:process'

const repoRoot = path.resolve(import.meta.dirname, '..')
const backendRoot = path.join(repoRoot, 'backend-go')
const frontendRoot = path.join(repoRoot, 'frontend')
const testRoot = path.join(repoRoot, 'testExample', 'frontend')
const tiers = JSON.parse(fs.readFileSync(path.join(repoRoot, 'testExample', 'tiers.json'), 'utf8'))

function parseArgs(argv) {
  const options = { base: null, only: null, files: null, short: false, guard: true, dryRun: false }
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === '--base' || arg === '--only' || arg === '--files') {
      const value = argv[++i]
      if (!value || value.startsWith('--')) usage(`${arg} 需要参数`)
      options[arg.slice(2)] = value
    } else if (arg === '--short') options.short = true
    else if (arg === '--no-guard') options.guard = false
    else if (arg === '--dry-run') options.dryRun = true
    else usage(`未知参数 ${arg}`)
  }
  if (options.only && !['go', 'frontend'].includes(options.only)) usage('--only 只接受 go 或 frontend')
  // 无效的 --base 是输入错误，不回退全量。
  if (options.base) {
    const verify = spawnSync('git', ['rev-parse', '--verify', '--quiet', `${options.base}^{commit}`], { cwd: repoRoot })
    if (verify.error) throw verify.error
    if (verify.status !== 0) usage(`--base ${options.base} 不是有效的提交引用`)
  }
  return options
}

function usage(message) {
  console.error(
    `[affected] ${message}\n用法：node scripts/affected-tests.mjs [--base <ref>] [--files a,b] [--only go|frontend] [--short] [--no-guard] [--dry-run]`
  )
  process.exit(2)
}

function run(cmd, args, cwd) {
  const result = spawnSync(cmd, args, { cwd, encoding: 'utf8', maxBuffer: 256 << 20 })
  if (result.error) throw result.error
  if (result.status !== 0) throw new Error(`${cmd} ${args.join(' ')} 失败（退出码 ${result.status}）\n${result.stderr}`)
  return result.stdout
}

function changedFiles(base) {
  const git = (...args) =>
    run('git', ['-c', 'core.quotepath=false', ...args], repoRoot)
      .split('\0')
      .filter(Boolean)
  const files = new Set([
    ...git('diff', '--name-only', '--no-renames', '-z', 'HEAD'),
    ...git('ls-files', '--others', '--exclude-standard', '-z')
  ])
  if (base) {
    for (const file of git('diff', '--name-only', '--no-renames', '-z', `${base}...HEAD`)) files.add(file)
  }
  return [...files].sort()
}

// Go 包下的 Markdown 可能是 go:embed 输入，交给 planGo 定位所属包。
function isDoc(file) {
  if (file.startsWith('backend-go/internal/')) return false
  return file.startsWith('docs/') || /\.md$/i.test(file) || file === 'LICENSE' || file.startsWith('.screenshots/')
}

// go list 的 -json 输出是连续的多个对象，顶层对象以行首的 } 结束。
function goPackages() {
  const fields = 'ImportPath,Dir,Deps,TestImports,XTestImports,TestGoFiles,XTestGoFiles'
  const output = run('go', ['list', `-json=${fields}`, './...'], backendRoot)
  return output
    .split(/^}\s*$/m)
    .map(chunk => chunk.trim())
    .filter(Boolean)
    .map(chunk => JSON.parse(`${chunk}\n}`))
}

function planGo(files) {
  const plan = { mode: 'skip', reasons: [], packages: [] }
  const relevant = files.filter(file => file.startsWith('backend-go/') && !isDoc(file))
  const trigger = files.find(file => tiers.fullTriggers.all.includes(file) || tiers.fullTriggers.go.includes(file))
  if (trigger) return { ...plan, mode: 'full', reasons: [`${trigger} 属于全量触发文件`] }
  if (!relevant.length) return { ...plan, reasons: ['没有影响 Go 测试的改动'] }

  const packages = goPackages()
  const byDir = new Map(packages.map(pkg => [path.resolve(pkg.Dir), pkg]))
  const rootPackage = byDir.get(path.resolve(backendRoot))
  const changed = new Set()
  // _test.go 不会被其它包导入，只改测试文件时只需重跑该包。
  const testOnly = new Set()
  for (const file of relevant) {
    const abs = path.join(repoRoot, file)
    const dir = path.dirname(abs)
    if (file.endsWith('.go')) {
      const pkg = byDir.get(dir)
      if (!pkg) {
        // 删除或新建的包目录无法从当前依赖图定位，按全量处理最安全。
        return { ...plan, mode: 'full', reasons: [`${file} 不属于当前任何 Go 包`] }
      }
      ;(file.endsWith('_test.go') ? testOnly : changed).add(pkg.ImportPath)
      continue
    }
    // 非 Go 文件（嵌入资源、testdata）归属最近的上级包；模块根目录只认 .go 文件。
    for (let cursor = dir; cursor.startsWith(backendRoot) && cursor !== backendRoot; cursor = path.dirname(cursor)) {
      const pkg = byDir.get(cursor)
      if (pkg && pkg !== rootPackage) {
        changed.add(pkg.ImportPath)
        break
      }
    }
  }
  for (const importPath of changed) testOnly.delete(importPath)
  if (!changed.size && !testOnly.size) return { ...plan, reasons: ['改动未落在任何 Go 包内'] }

  const byPath = new Map(packages.map(pkg => [pkg.ImportPath, pkg]))
  const testClosure = pkg => {
    const closure = new Set([pkg.ImportPath, ...(pkg.Deps ?? [])])
    for (const imported of [...(pkg.TestImports ?? []), ...(pkg.XTestImports ?? [])]) {
      closure.add(imported)
      for (const dep of byPath.get(imported)?.Deps ?? []) closure.add(dep)
    }
    return closure
  }
  const tested = packages.filter(pkg => (pkg.TestGoFiles?.length ?? 0) + (pkg.XTestGoFiles?.length ?? 0) > 0)
  const closures = new Map(tested.map(pkg => [pkg.ImportPath, testClosure(pkg)]))
  const modulePrefix = rootPackage ? `${rootPackage.ImportPath}/` : ''
  const short = importPath => (importPath.startsWith(modulePrefix) ? importPath.slice(modulePrefix.length) : importPath)

  for (const importPath of changed) {
    const fanIn = [...closures.values()].filter(closure => closure.has(importPath)).length
    if (fanIn >= tiers.fanInThreshold) {
      return {
        ...plan,
        mode: 'full',
        reasons: [`${short(importPath)} 被 ${fanIn} 个测试包依赖（阈值 ${tiers.fanInThreshold}）`]
      }
    }
  }
  const affected = tested.filter(
    pkg => testOnly.has(pkg.ImportPath) || [...changed].some(importPath => closures.get(pkg.ImportPath).has(importPath))
  )
  const toArg = pkg => {
    const rel = path.relative(backendRoot, pkg.Dir).split(path.sep).join('/')
    return rel ? `./${rel}` : '.'
  }
  const reasons = []
  if (changed.size) reasons.push(`源码改动包：${[...changed].map(short).join('、')}`)
  if (testOnly.size) reasons.push(`仅测试改动包：${[...testOnly].map(short).join('、')}`)
  return { mode: affected.length ? 'affected' : 'skip', reasons, packages: affected.map(toArg) }
}

function planFrontend(files) {
  const plan = { mode: 'skip', reasons: [], files: [] }
  const trigger = files.find(
    file => tiers.fullTriggers.all.includes(file) || tiers.fullTriggers.frontend.includes(file)
  )
  if (trigger) return { ...plan, mode: 'full', reasons: [`${trigger} 属于全量触发文件`] }
  const relevant = files.filter(
    file => (file.startsWith('frontend/src/') || file.startsWith('testExample/frontend/')) && /\.(ts|vue)$/.test(file)
  )
  // vitest related 只能从现存文件追踪模块图，删除的模块无法定位曾经的引用方。
  const removed = relevant.find(file => !fs.existsSync(path.join(repoRoot, file)))
  if (removed) return { ...plan, mode: 'full', reasons: [`${removed} 已删除，无法追踪引用方`] }
  if (!relevant.length) return { ...plan, reasons: ['没有影响前端测试的改动'] }
  return { mode: 'affected', reasons: [`改动文件 ${relevant.length} 个，由 vitest related 追踪`], files: relevant }
}

function goCommand(plan, options) {
  const guard = options.guard ? tiers.guard.go : []
  const flags = options.short ? ['-short'] : []
  if (plan.mode === 'full') return ['test', ...flags, './...']
  const packages = [...new Set([...guard, ...plan.packages])]
  return packages.length ? ['test', ...flags, ...packages] : null
}

function frontendCommand(plan, options) {
  const vitest = path.join(frontendRoot, 'node_modules', 'vitest', 'vitest.mjs')
  if (plan.mode === 'full') return [vitest, 'run', '--passWithNoTests']
  const guard = options.guard ? tiers.guard.frontend.map(file => path.join(testRoot, file)) : []
  const files = new Set([...plan.files.map(file => path.join(repoRoot, file)), ...guard])
  return files.size ? [vitest, 'related', '--run', ...files] : null
}

function report(label, plan, command, cmdName, options) {
  const mode = { full: '全量', affected: options.guard ? '增量 + 护栏' : '增量', skip: command ? '仅护栏' : '跳过' }[
    plan.mode
  ]
  console.log(`[affected] ${label}：${mode}（${plan.reasons.join('；')}）`)
  if (plan.packages?.length) console.log(`  受影响测试包 ${plan.packages.length} 个：${plan.packages.join(' ')}`)
  if (command) {
    const shown = command.map(arg =>
      path.isAbsolute(arg) ? path.relative(repoRoot, arg).split(path.sep).join('/') : arg
    )
    console.log(`  命令：${cmdName} ${shown.join(' ')}`)
  } else {
    console.log('  命令：无')
  }
}

// 判定失败（如 go list 出错）时回退全量，宁可多跑也不漏跑。
function planOrFull(planner, files) {
  if (files === null) return { mode: 'full', reasons: ['无法取得改动列表'], packages: [], files: [] }
  try {
    return planner(files)
  } catch (error) {
    return {
      mode: 'full',
      reasons: [`增量判定失败，回退全量：${error.message.split('\n')[0]}`],
      packages: [],
      files: []
    }
  }
}

function validateGuard(side) {
  // 护栏名单写错或测试被删除后，go test / vitest 对空目标会正常退出，必须在这里拦下。
  const problems = []
  if (side !== 'go') {
    const missingFrontend = tiers.guard.frontend.filter(file => !fs.existsSync(path.join(testRoot, file)))
    if (missingFrontend.length) problems.push(`前端护栏测试不存在：${missingFrontend.join('、')}`)
  }
  if (side !== 'frontend') {
    if (!tiers.guard.go.length) {
      problems.push('Go 护栏名单为空')
    } else {
      const packages = goPackages()
      const byDir = new Map(packages.map(pkg => [path.resolve(pkg.Dir), pkg]))
      for (const guard of tiers.guard.go) {
        const pkg = byDir.get(path.resolve(backendRoot, guard))
        if (!pkg) {
          problems.push(`Go 护栏包不存在：${guard}`)
          continue
        }
        if ((pkg.TestGoFiles?.length ?? 0) + (pkg.XTestGoFiles?.length ?? 0) === 0) {
          problems.push(`Go 护栏包没有测试文件：${guard}`)
        }
      }
    }
  }
  return problems
}

const options = parseArgs(process.argv.slice(2))
if (options.guard) {
  let problems
  try {
    problems = validateGuard(options.only)
  } catch (error) {
    console.error(`[affected] 护栏名单校验失败：${error.message.split('\n')[0]}`)
    process.exit(1)
  }
  if (problems.length) {
    console.error(`[affected] 护栏名单无效：\n${problems.join('\n')}`)
    process.exit(1)
  }
}
let files = null
if (options.files) {
  files = options.files
    .split(',')
    .map(file => file.trim().replaceAll('\\', '/'))
    .filter(Boolean)
} else {
  try {
    files = changedFiles(options.base)
  } catch (error) {
    console.error(`[affected] 读取 git 改动失败，回退全量：${error.message.split('\n')[0]}`)
  }
}
const docsOnly = files !== null && files.length > 0 && files.every(isDoc)
if (files !== null)
  console.log(`[affected] 改动文件 ${files.length} 个${options.base ? `（含 ${options.base}...HEAD）` : ''}`)
if (docsOnly) {
  console.log('[affected] 只有文档改动，跳过全部测试')
  process.exit(0)
}

const steps = []
if (options.only !== 'frontend') {
  const plan = planOrFull(planGo, files)
  const command = goCommand(plan, options)
  report('Go', plan, command, 'go', options)
  if (command) steps.push({ label: 'Go', cmd: 'go', args: command, cwd: backendRoot })
}
if (options.only !== 'go') {
  const plan = planOrFull(planFrontend, files)
  const command = frontendCommand(plan, options)
  report('前端', plan, command, 'node', options)
  if (command) steps.push({ label: '前端', cmd: process.execPath, args: command, cwd: frontendRoot })
}

if (!options.dryRun) {
  for (const step of steps) {
    const result = spawnSync(step.cmd, step.args, { cwd: step.cwd, stdio: 'inherit' })
    if (result.error) throw result.error
    if (result.status !== 0) {
      console.error(`[affected] ${step.label}测试失败（退出码 ${result.status}）`)
      process.exit(result.status ?? 1)
    }
  }
}
