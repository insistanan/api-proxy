// 执行门禁：先检查源码跟踪和行尾，再校验目录登记和文档引用，
// 然后并行运行格式、lint、架构边界与测试。Git 暂存区隔离构建默认只在 CI 或 --full 时执行，
// 避免本地每次验证都重复做一次完整前端与 Go 构建。
// 测试分两层：默认（日常与 PR）跑核心护栏 + 增量测试，并跳过 testing.Short() 标记的慢测试；
// --full（本地全量、发版）跑全量回归。--base <ref> 让增量判定额外包含 <ref>...HEAD 的提交差异。
// 根 Makefile 的 check 目标也调用本脚本，未安装 make 时可直接使用 npm run check。
import { spawn, spawnSync } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import process from 'node:process'
import { checkDocumentContracts } from './doc-contracts.mjs'

const isWin = process.platform === 'win32'
// 只用 GitHub Actions 的专属标记判断 CI：部分本地终端也会设置通用 CI=true，
// 若据此判断会让本地每次验证都跑隔离构建。本地可用 --full 强制包含。
// 隔离构建会复制暂存区并重新跑前端 build 与 Go 链接，是整条门禁最重的一步。
const isCI = process.env.GITHUB_ACTIONS === 'true'
const fullGate = process.argv.includes('--full') || process.env.CHECK_FULL === '1'
const baseIndex = process.argv.indexOf('--base')
const baseRef = baseIndex === -1 ? null : process.argv[baseIndex + 1]
let comparisonBase = null

const runIsolatedBuild = process.env.CHECK_SKIP_ISOLATED_BUILD !== '1' && (isCI || fullGate)
const localWarnings = []

function ensureHooksPath() {
  const r = spawnSync('git', ['config', '--local', '--get', 'core.hooksPath'], { encoding: 'utf8' })
  if (r.status === 0 && r.stdout.trim() === '.githooks') return
  const set = spawnSync('git', ['config', '--local', 'core.hooksPath', '.githooks'], { encoding: 'utf8' })
  if (set.status !== 0) fail('设置 core.hooksPath', set.stderr)
}

function fail(name, detail) {
  console.error(`\n[check] FAILED: ${name}`)
  if (detail) console.error(detail)
  process.exit(1)
}

// 带输出校验的步骤：命令本身退出码为 0 不代表通过（如 gofmt -l）。
// warnOnly 为真时仅把 validate 报出的问题记为警告并继续执行后续步骤，命令本身失败仍中断。
function runValidated(name, cmd, args, cwd, validate, { warnOnly = false } = {}) {
  console.log(`\n==> ${name}`)
  const r = spawnSync(cmd, args, { cwd, encoding: 'utf8' })
  if (r.error) fail(name, r.error.message)
  if (r.status !== 0) fail(name, r.stdout + r.stderr)
  const problem = validate(r.stdout)
  if (problem) {
    if (warnOnly) {
      localWarnings.push(name)
      console.warn(`[check] WARN: ${name}\n${problem}`)
      return
    }
    fail(name, problem)
  }
  console.log('[check] OK')
}

// 并行任务只在成功时输出简短结论，失败时再回放完整输出，避免多进程日志互相穿插。
// echoPrefix 指定成功时也要回放的行前缀，如增量测试的判定摘要。
function runTask(name, cmd, args, cwd, { echoPrefix, ...opts } = {}) {
  return new Promise((resolve, reject) => {
    console.log(`\n==> ${name}（并行）`)
    const child = spawn(cmd, args, { cwd, ...opts })
    let output = ''
    const collect = chunk => {
      output += chunk.toString()
    }
    child.stdout?.on('data', collect)
    child.stderr?.on('data', collect)
    child.on('error', error => reject(new Error(`${name} 启动失败：${error.message}`)))
    child.on('close', (code, signal) => {
      if (code === 0) {
        if (echoPrefix) {
          for (const line of output.split(/\r?\n/)) if (line.startsWith(echoPrefix)) console.log(line)
        }
        console.log(`[check] OK (${name})`)
        resolve()
      } else {
        reject(new Error(`${name} 失败（退出码 ${code}${signal ? `，信号 ${signal}` : ''}）\n${output}`))
      }
    })
  })
}

function npmRunTask(name, script) {
  return isWin
    ? runTask(name, `npm run ${script}`, [], 'frontend', { shell: true })
    : runTask(name, 'npm', ['run', script], 'frontend')
}

function npxTask(name, args) {
  return isWin
    ? runTask(name, `npx ${args.join(' ')}`, [], 'frontend', { shell: true })
    : runTask(name, 'npx', args, 'frontend')
}

if (baseIndex !== -1 && (!baseRef || baseRef.startsWith('--')))
  fail('参数校验', '--base 需要一个 git 引用，例如 --base origin/main')
if (fullGate && baseRef) fail('参数校验', '--full 执行全量回归，不需要 --base')
if (baseRef) {
  const verify = spawnSync('git', ['rev-parse', '--verify', '--quiet', `${baseRef}^{commit}`], { encoding: 'utf8' })
  if (verify.error) fail('参数校验', verify.error.message)
  if (verify.status !== 0) fail('参数校验', `--base ${baseRef} 不是有效的提交引用`)
  const mergeBase = spawnSync('git', ['merge-base', 'HEAD', baseRef], { encoding: 'utf8' })
  if (mergeBase.error) fail('比较基准', mergeBase.error.message)
  if (mergeBase.status !== 0 || !mergeBase.stdout.trim()) fail('比较基准', mergeBase.stderr || '无法确定共同祖先')
  comparisonBase = mergeBase.stdout.trim()
}

ensureHooksPath()

// 不传 --exclude-standard：被 ignore 的源码也必须检查，否则本地测试会掩盖提交缺件。
// 本地未暂存新文件时降级为警告以便继续跑完后续门禁；CI 与 --full 仍严格报错。
runValidated(
  '后端源码跟踪校验（含被忽略文件）',
  'git',
  ['ls-files', '--others', '-z', '--', ':(top,glob)backend-go/*.go', 'backend-go/cmd/', 'backend-go/internal/'],
  '.',
  out =>
    out &&
    `以下后端文件未进入 Git 暂存区，请检查忽略规则并显式 git add：\n${out.split('\0').filter(Boolean).join('\n')}`,
  { warnOnly: !runIsolatedBuild }
)

runValidated('工作区 LF 校验', 'git', ['ls-files', '--eol', '-z'], '.', out => {
  const invalid = out.split('\0').filter(entry => /^i\/\S+\s+w\/(crlf|mixed)\s/.test(entry))
  if (invalid.length) return `请将以下文件的行尾转换为 LF：\n${invalid.map(entry => entry.split('\t')[1]).join('\n')}`
})

// 登记范围与架构分层分开。前者限制新目录，后者检查包之间的导入。
const directoryRegistry = {
  '.': '.githooks .github backend-go docs forest-assets frontend scripts testExample',
  'backend-go/cmd': 'agentflow_archive server stream_verify',
  'backend-go/internal':
    'api clients dialogue infra insights management orchestration protocol proxycore safety storage',
  'backend-go/internal/api':
    'admin channels chat clients common decisions embeddings gemini images messages modelapi responses search streams system',
  'backend-go/internal/clients':
    'agentpaths builtinskills extensions filetxn history mcpsync piagent pimodels piroam plugins skills'
}

// 已物理删除的 internal 顶层模块。文档再出现这些名字会误导人和 AI。
const REMOVED_INTERNAL_MODULES = ['eval', 'handlers', 'admin']
const INTERNAL_MODULE_DOCS = ['backend-go/AGENTS.md', 'docs/开发/架构说明.md']

function checkDirectoryAndDocRegistries() {
  const gateName = '目录登记与文档引用'
  const tracked = spawnSync('git', ['ls-files', '--cached', '-z'], { encoding: 'utf8' })
  if (tracked.error || tracked.status !== 0) fail(gateName, tracked.error?.message ?? tracked.stderr)
  const paths = tracked.stdout.split('\0').filter(Boolean)
  const roots = new Set()
  const problems = []
  for (const file of paths) {
    if (file.includes('/')) roots.add(file.split('/')[0])
    if (/(^|\/)\.(?:config|ccb_config)\//i.test(file) || /^testExample\/temptest\//i.test(file)) {
      problems.push(`禁止跟踪运行数据或一次性测试：${file}`)
    }
  }
  const subdirs = dir =>
    fs
      .readdirSync(dir, { withFileTypes: true })
      .filter(e => e.isDirectory())
      .map(e => e.name)
  for (const [dir, names] of Object.entries(directoryRegistry)) {
    const registered = new Set(names.split(' '))
    const actual = dir === '.' ? roots : new Set(subdirs(dir))
    for (const name of actual) {
      if (!registered.has(name)) problems.push(`请在 scripts/check.mjs 的 directoryRegistry 登记 ${dir}/${name}`)
    }
    for (const name of registered) {
      if (!actual.has(name)) problems.push(`请清理失效的目录登记 ${dir}/${name}`)
    }
  }

  for (const dir of ['.', 'backend-go', 'frontend']) {
    const alias = path.join(dir, 'CLAUDE.md')
    if (fs.readFileSync(alias, 'utf8').trim() !== '@AGENTS.md' || !fs.existsSync(path.join(dir, 'AGENTS.md'))) {
      problems.push(`${alias} 应只引用同目录的 @AGENTS.md`)
    }
  }

  // 后端 internal 模块文档反向校验
  const actualInternal = new Set(directoryRegistry['backend-go/internal'].split(' '))
  for (const docPath of INTERNAL_MODULE_DOCS) {
    const text = fs.readFileSync(docPath, 'utf8')
    for (const name of REMOVED_INTERNAL_MODULES) {
      // 兼容三种写法：表格/行内代码的 `eval/`、全路径 internal/eval、
      // 以及 docs/开发/架构说明.md 目录树里不带反引号的 `├── eval/`。
      const bareEntry = new RegExp('(^|[\\s`|│├└─-])' + name + '(/|\\s*模块)', 'm')
      if (text.includes('`' + name + '`') || text.includes('internal/' + name) || bareEntry.test(text)) {
        problems.push(`[反向校验] ${docPath} 仍登记已删除模块 ${name}/`)
      }
    }
    // 只识别 module 根下的 internal，避免把 dialogue/internal 等嵌套包当成顶层模块。
    for (const match of text.matchAll(/(?<![\w/])(?:backend-go\/)?internal\/([a-z][a-z0-9_-]*)/g)) {
      const name = match[1]
      if (!actualInternal.has(name)) {
        problems.push(`[反向校验] ${docPath} 登记了不存在的模块 internal/${name}/`)
      }
    }
    for (const match of text.matchAll(/^- \*\*`([a-z][a-z0-9_-]*)\/`/gm)) {
      const name = match[1]
      if (!actualInternal.has(name)) {
        problems.push(`[反向校验] ${docPath} 顶层模块条目 ${name}/ 在 backend-go/internal 中不存在`)
      }
    }
  }

  if (problems.length) fail(gateName, problems.join('\n'))
  console.log('[check] OK')
}

checkDirectoryAndDocRegistries()
try {
  checkDocumentContracts()
} catch (error) {
  fail('协议、双语文档与依赖锁契约', error.message)
}

runValidated('后端 gofmt 校验', 'gofmt', ['-l', '.'], 'backend-go', out => out.trim() && `以下文件未格式化:\n${out}`)

// golangci-lint 的 standard 规则集已包含 govet，独立 go vet 属重复检查，不再执行。
// 增量检查拦全部新增问题（issues.new），全量检查强拦已清零的 errcheck 与 funlen（160 行）。
// 未安装时显式失败并给出安装命令，不静默跳过。
if (spawnSync(isWin ? 'where' : 'which', ['golangci-lint'], { encoding: 'utf8' }).status !== 0) {
  fail(
    '后端 golangci-lint',
    '未找到 golangci-lint。请运行 `cd backend-go && make lint` 自动安装，或执行 go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0'
  )
}

// 后端与前端各成一条并行泳道；泳道内部也并行，墙钟时间由最慢的单项决定。
// ESLint 本地启用结果缓存（缓存放在 node_modules 内，不入仓），CI 保持冷启动。
const eslintArgs = ['eslint', '.', '--ext', '.vue,.js,.ts', '--max-warnings', '0']
if (!isCI) eslintArgs.push('--cache', '--cache-location', 'node_modules/.cache/eslint/')
// testExample/frontend 位于 frontend 之外，用其目录内转发的前端 ESLint 配置单独检查。
const testEslintArgs = [
  path.resolve('frontend/node_modules/eslint/bin/eslint.js'),
  '.',
  '--ext',
  '.js,.ts',
  '--max-warnings',
  '0'
]
if (!isCI)
  testEslintArgs.push('--cache', '--cache-location', path.resolve('frontend/node_modules/.cache/eslint-test-example/'))

// 增量测试由 affected-tests.mjs 按改动判定，判定失败时它会自行回退全量；成功时也回放判定摘要，便于看到回退原因。
const affectedArgs = side => [
  'scripts/affected-tests.mjs',
  '--only',
  side,
  '--short',
  ...(comparisonBase ? ['--base', comparisonBase] : [])
]
const affectedTask = (name, side) =>
  runTask(name, process.execPath, affectedArgs(side), '.', { echoPrefix: '[affected]' })
const testTier = fullGate ? '全量回归' : '护栏 + 增量'

// 等一条泳道内所有任务结束再汇总失败，避免某个任务报错时留下未退出的子进程。
async function settleLane(tasks) {
  const results = await Promise.allSettled(tasks)
  const errors = results
    .filter(result => result.status === 'rejected')
    .map(result => (result.reason instanceof Error ? result.reason.message : String(result.reason)))
  if (errors.length) throw new Error(errors.join('\n\n'))
}

// 两次 golangci-lint 串行复用缓存，避免并发争用构建缓存锁。
const runBackendLint = async () => {
  const args = ['run', ...(comparisonBase ? ['--new=false', `--new-from-rev=${comparisonBase}`] : [])]
  await runTask('后端 golangci-lint（增量）', 'golangci-lint', args, 'backend-go')
  await runTask(
    '后端 golangci-lint（全量 errcheck + funlen）',
    'golangci-lint',
    ['run', '--new=false', '--enable-only=errcheck,funlen'],
    'backend-go'
  )
}

const backendLane = () =>
  settleLane([
    runBackendLint(),
    fullGate
      ? runTask(`后端 go test（${testTier}）`, 'go', ['test', './...'], 'backend-go')
      : affectedTask(`后端 go test（${testTier}）`, 'go')
  ])

const frontendLane = () =>
  settleLane([
    npmRunTask('前端 type-check（含 testExample）+ 图标扫描', 'check'),
    npmRunTask('前端 Prettier 格式校验', 'format:check'),
    fullGate
      ? npmRunTask(`前端单元测试（${testTier}）`, 'test')
      : affectedTask(`前端单元测试（${testTier}）`, 'frontend'),
    npxTask('前端 ESLint 校验', eslintArgs),
    runTask('testExample 前端测试 ESLint 校验', process.execPath, testEslintArgs, 'testExample/frontend')
  ])

const laneResults = await Promise.allSettled([
  backendLane(),
  frontendLane(),
  runTask('文档与锁契约回归', process.execPath, ['--test', 'testExample/doc-contracts.test.mjs'], '.'),
  runTask('架构边界检查', process.execPath, ['scripts/arch-check.mjs', ...(fullGate ? ['--frontend-only'] : [])], '.')
])
const laneErrors = laneResults
  .filter(result => result.status === 'rejected')
  .map(result => (result.reason instanceof Error ? result.reason.message : String(result.reason)))
if (laneErrors.length) fail('并行检查', laneErrors.join('\n\n'))

// 只导出暂存区文件，避免工作区中未提交的文件补齐了实际缺失的入口或依赖。
// node_modules 是唯一复用的本机目录；前端产物在隔离目录重新生成并经统一脚本复制。
// 这一步重复了完整前端构建与 Go 链接，本地与 main/PR 门禁默认跳过；
// CI 工作流显式跳过，由 Release 构建真实产物；本地 --full 执行。
if (runIsolatedBuild) {
  console.log('\n==> Git 暂存区隔离构建（前端 + cmd/server）')
  const snapshot = fs.mkdtempSync(path.join(os.tmpdir(), 'api-proxy-check-'))
  let snapshotError
  try {
    const buildStep = (cmd, args, cwd = snapshot, options = {}) => {
      const result = spawnSync(cmd, args, { cwd, stdio: 'inherit', ...options })
      if (result.error) throw result.error
      if (result.status !== 0) throw new Error(`${cmd} 失败（退出码 ${result.status}，信号 ${result.signal}）`)
    }
    buildStep('git', ['checkout-index', '--all', `--prefix=${snapshot.replaceAll('\\', '/')}/`], process.cwd())
    fs.symlinkSync(
      path.resolve('frontend/node_modules'),
      path.join(snapshot, 'frontend/node_modules'),
      isWin ? 'junction' : 'dir'
    )
    buildStep(
      isWin ? 'npm run build' : 'npm',
      isWin ? [] : ['run', 'build'],
      path.join(snapshot, 'frontend'),
      isWin ? { shell: true } : {}
    )
    buildStep(
      'go',
      ['build', '-mod=readonly', '-o', path.join(snapshot, isWin ? 'api-proxy.exe' : 'api-proxy'), './cmd/server'],
      path.join(snapshot, 'backend-go'),
      {
        env: { ...process.env, CGO_ENABLED: '0', GOWORK: 'off' }
      }
    )
  } catch (error) {
    snapshotError = error
  } finally {
    fs.rmSync(snapshot, { recursive: true, force: true })
  }
  if (snapshotError) fail('Git 暂存区隔离构建', snapshotError.message)
  console.log('[check] OK（只验证暂存区内容；提交前请暂存全部待提交修改）')
} else {
  console.log('\n==> Git 暂存区隔离构建')
  console.log('[check] SKIP：当前门禁未执行隔离构建；发布工作流独立编译，本地使用 --full')
}

const warningSuffix = localWarnings.length ? `，含 ${localWarnings.length} 项本地警告` : ''
console.log(
  runIsolatedBuild
    ? `\n[check] 门禁通过（测试：${testTier}，含暂存区隔离构建）`
    : `\n[check] 本地门禁通过（测试：${testTier}；已跳过暂存区隔离构建${warningSuffix}；发布前请用 --full 或依赖 CI）`
)
