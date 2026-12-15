import fs from 'node:fs'
import path from 'node:path'
import { createRequire } from 'node:module'

const root = path.resolve(import.meta.dirname, '..')
const require = createRequire(path.join(root, 'frontend/package.json'))
const ts = require('typescript')
const read = file => fs.readFileSync(path.join(root, file), 'utf8')
const sorted = values => [...new Set(values)].sort()
const equal = (left, right) => JSON.stringify(left) === JSON.stringify(right)

// 只解释元数据中的字面量，遇到新的表达式显式要求更新提取器。
function literals(file) {
  const source = ts.createSourceFile(file, read(file), ts.ScriptTarget.Latest, true)
  const declarations = new Map()
  for (const statement of source.statements) {
    if (!ts.isVariableStatement(statement)) continue
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && declaration.initializer)
        declarations.set(declaration.name.text, declaration.initializer)
    }
  }
  const evaluate = node => {
    if (ts.isAsExpression(node) || ts.isSatisfiesExpression(node) || ts.isParenthesizedExpression(node))
      return evaluate(node.expression)
    if (ts.isStringLiteral(node)) return node.text
    if (ts.isIdentifier(node) && declarations.has(node.text)) return evaluate(declarations.get(node.text))
    if (ts.isArrayLiteralExpression(node)) return node.elements.map(evaluate)
    if (ts.isObjectLiteralExpression(node)) {
      return Object.fromEntries(
        node.properties.map(property => {
          if (!ts.isPropertyAssignment(property)) throw new Error(`${file} 的元数据含不支持的属性`)
          return [property.name.text, evaluate(property.initializer)]
        })
      )
    }
    throw new Error(`${file} 的元数据含不支持的表达式：${node.getText(source)}`)
  }
  return name => {
    if (!declarations.has(name)) throw new Error(`${file} 缺少 ${name}`)
    return evaluate(declarations.get(name))
  }
}

function capture(text, pattern, label) {
  const match = text.match(pattern)
  if (!match) throw new Error(`无法提取 ${label}，请同步事实提取器`)
  return match[1]
}

export function protocolFacts() {
  const kinds = literals('frontend/src/types/channel.ts')('API_TABS')
  const options = literals('frontend/src/features/channels/composables/useChannelModalOptions.ts')('protocolOptions')
  const labels = literals('frontend/src/features/channels/services/channel-api.ts')('API_TAB_LABELS')
  const cases = text => sorted([...text.matchAll(/case\s+"([a-z]+)"\s*:/g)].map(match => match[1]))
  const messages = cases(
    capture(
      read('backend-go/internal/protocol/providers/provider.go'),
      /func GetProvider\([^]*?(switch[^]*)/,
      'Messages Provider'
    )
  )
  const responses = sorted(
    [
      ...read('backend-go/internal/protocol/converters/responses_protocol.go').matchAll(
        /ResponsesUpstream\w+\s*=\s*"([a-z]+)"/g
      )
    ].map(match => match[1])
  )
  const gemini = sorted([
    'gemini',
    ...[
      ...capture(
        read('backend-go/internal/api/gemini/handler.go'),
        /var convertedEndpoints\s*=\s*map\[string\]string\{([^}]+)\}/,
        'Gemini 转换端点'
      ).matchAll(/"([a-z]+)"\s*:/g)
    ].map(match => match[1])
  ])
  const images = cases(
    capture(
      read('backend-go/internal/infra/config/config_images.go'),
      /switch upstream.ServiceType\s*\{([^]*?)default:/,
      'Images 协议校验'
    )
  )
  const native = read('backend-go/internal/infra/config/config_embeddings.go')
  const openai = capture(
    native,
    /upstream.ServiceType\s*==\s*""\s*\|\|\s*upstream.ServiceType\s*==\s*"([a-z]+)"/,
    '原生 JSON 协议'
  )
  const chat = capture(
    read('backend-go/internal/infra/config/config_validation.go'),
    /case "chat":\s*if upstream.ServiceType != "([a-z]+)"/,
    'Chat 协议校验'
  )
  const supported = { messages, responses, gemini, images, chat: [chat], embeddings: [openai], decisions: [openai] }
  const routes = new Map()
  for (const match of read('backend-go/cmd/server/app_routes_proxy.go').matchAll(
    /proxy\.POST\("([^"]+)",\s*(\w+)\./g
  )) {
    if (!routes.has(match[2])) routes.set(match[2], [])
    routes.get(match[2]).push(match[1])
  }
  return kinds.map(kind => {
    if (!supported[kind]?.length || !routes.get(kind)?.length) throw new Error(`${kind} 缺少代理接线事实`)
    const declared = sorted(options[kind].services.map(option => option.value))
    if (!equal(declared, sorted(supported[kind]))) throw new Error(`${kind} 渠道选项与实际上游支持不一致`)
    return { kind, label: labels[kind], services: declared, routes: routes.get(kind) }
  })
}

function checkCompatibility(problems) {
  const table = capture(
    read('docs/渠道与协议.md'),
    /<!-- protocol-facts:start -->([^]*?)<!-- protocol-facts:end -->/,
    '协议兼容表'
  )
  const rows = new Map(
    table
      .split(/\r?\n/)
      .filter(line => line.startsWith('| '))
      .map(line => {
        const cells = line.split('|').map(cell => cell.trim())
        return [cells[1], sorted([...cells[2].matchAll(/`([a-z]+)`/g)].map(match => match[1]))]
      })
  )
  const documented = documentedPostRoutes(read('README.md'))
  for (const fact of protocolFacts()) {
    if (!equal(rows.get(fact.label), fact.services)) problems.push(`协议兼容表的 ${fact.label} 事实列与源码不一致`)
    for (const route of fact.routes) {
      if (!documented.has(route.replace(/\*[^/]*/, '*'))) problems.push(`README 缺少 ${fact.kind} 代理端点：${route}`)
    }
  }
}

export function documentedPostRoutes(text) {
  return new Set(
    text.split(/\r?\n/).flatMap(line => {
      let method
      return [...line.matchAll(/`(?:(GET|POST|PUT|PATCH|DELETE|HEAD) )?(\/[a-z][^`\r\n]*)`/g)].flatMap(
        ([, declared, endpoint]) => {
          method = declared ?? method
          if (method !== 'POST') return []
          const route = endpoint.replace(/\*[^/]*/, '*')
          const variants = route.match(/\{([^{}]+)\}/)
          const routes = variants ? variants[1].split(',').map(value => route.replace(variants[0], value)) : [route]
          if (routes.some(value => /[{}]/.test(value))) throw new Error(`未支持的 README 端点表达式：${endpoint}`)
          return routes
        }
      )
    })
  )
}

export function readmeFacts(text) {
  const code = [...text.matchAll(/`([^`\r\n]+)`/g)].map(match => match[1])
  const endpoints = sorted(code.filter(value => /^(?:(?:GET|POST|PUT|PATCH|DELETE|HEAD) )?\/[a-z]/.test(value)))
  const variables = sorted([
    ...code.filter(value => /^[A-Z][A-Z0-9_]*$/.test(value)),
    ...[...text.matchAll(/\$env:([A-Z][A-Z0-9_]*)/g)].map(match => match[1])
  ])
  const links = sorted(
    [...text.matchAll(/\]\(([^)]+)\)/g)]
      .map(match => match[1])
      .filter(link => !/^(?:https?:|#)/.test(link))
      .map(link => link.split('#')[0])
  )
  return { endpoints, variables, links }
}

function checkReadmes(problems) {
  const chinese = readmeFacts(read('README.md'))
  const english = readmeFacts(read('README-en.md'))
  for (const key of Object.keys(chinese)) {
    if (!equal(chinese[key], english[key])) problems.push(`中英文 README 的 ${key} 不一致`)
  }
  const allLinks = sorted(
    [read('README.md'), read('README-en.md')].flatMap(text =>
      [...text.matchAll(/\]\(([^)]+)\)/g)].map(match => match[1]).filter(link => !/^(?:https?:|#)/.test(link))
    )
  )
  for (const target of allLinks) {
    const [file, fragment] = decodeURI(target).split('#')
    const fullPath = path.resolve(root, file)
    if (!fs.existsSync(fullPath)) problems.push(`README 相对链接不存在：${target}`)
    else if (fragment && file.endsWith('.md') && !headingAnchors(fs.readFileSync(fullPath, 'utf8')).has(fragment))
      problems.push(`README 章节链接不存在：${target}`)
  }
}

export function headingAnchors(text) {
  const anchors = new Set()
  const counts = new Map()
  for (const match of text.matchAll(/^#{1,6}\s+(.+)$/gm)) {
    const base = match[1]
      .trim()
      .toLowerCase()
      .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
      .replace(/[^\p{L}\p{N}\p{M}_\s-]/gu, '')
      .replace(/\s/g, '-')
    const count = counts.get(base) ?? 0
    anchors.add(count ? `${base}-${count}` : base)
    counts.set(base, count + 1)
  }
  return anchors
}

// 当前 manifest 使用数字版本、^ 和 ~；新增其它范围时显式扩展此解析器。
export function satisfies(version, range) {
  if (!/^\d+\.\d+\.\d+$/.test(version) || !/^[~^]?\d+(?:\.\d+){0,2}$/.test(range))
    throw new Error(`未支持的依赖范围：${version} / ${range}`)
  const actual = version.split('.').map(Number)
  const parts = range.replace(/^[~^]/, '').split('.').map(Number)
  const lower = [...parts, ...Array(3 - parts.length).fill(0)]
  const compare = (left, right) => left.reduce((result, value, index) => result || Math.sign(value - right[index]), 0)
  if (range[0] !== '^' && range[0] !== '~' && parts.length === 3) return compare(actual, lower) === 0
  const upper = [...lower]
  const bump =
    range[0] === '^'
      ? lower[0] || parts.length === 1
        ? 0
        : lower[1] || parts.length === 2
          ? 1
          : 2
      : range[0] === '~'
        ? parts.length > 1
          ? 1
          : 0
        : parts.length - 1
  upper[bump]++
  upper.fill(0, bump + 1)
  return compare(actual, lower) >= 0 && compare(actual, upper) < 0
}

function checkLocks(problems) {
  const manifest = JSON.parse(read('frontend/package.json'))
  const npm = JSON.parse(read('frontend/package-lock.json'))
  const bun = ts.parseConfigFileTextToJson('frontend/bun.lock', read('frontend/bun.lock'))
  if (bun.error) throw new Error(ts.flattenDiagnosticMessageText(bun.error.messageText, '\n'))
  const normalize = value => Object.fromEntries(Object.entries(value ?? {}).sort(([a], [b]) => a.localeCompare(b)))
  for (const category of ['dependencies', 'devDependencies', 'optionalDependencies', 'peerDependencies']) {
    const wanted = normalize(manifest[category])
    for (const [name, locked] of [
      ['package-lock.json', npm.packages?.['']],
      ['bun.lock', bun.config.workspaces?.['']]
    ]) {
      if (!locked || !equal(wanted, normalize(locked[category])))
        problems.push(`${name} 的 ${category} 与 package.json 不一致`)
    }
    for (const name of Object.keys(wanted)) {
      const npmEntry = npm.packages?.[`node_modules/${name}`]
      const bunEntry = bun.config.packages?.[name]
      const bunVersion =
        typeof bunEntry?.[0] === 'string' && bunEntry[0].startsWith(`${name}@`)
          ? bunEntry[0].slice(name.length + 1)
          : undefined
      if (!npmEntry?.version || !bunVersion) problems.push(`锁文件缺少 ${name} 的直接依赖解析`)
      else {
        for (const [lock, version] of [
          ['package-lock.json', npmEntry.version],
          ['bun.lock', bunVersion]
        ]) {
          if (!satisfies(version, wanted[name])) problems.push(`${lock} 的 ${name}@${version} 不满足 ${wanted[name]}`)
        }
      }
    }
  }
}

export function checkDocumentContracts() {
  const problems = []
  checkCompatibility(problems)
  checkReadmes(problems)
  checkLocks(problems)
  if (problems.length) throw new Error(problems.join('\n'))
}
