import { parseArgs } from 'node:util'
import { homedir } from 'node:os'
import { join } from 'node:path'
import { readFile } from 'node:fs/promises'

const HELP = `Usage: node flow.mjs <start|event|finish|status> [options]

Commands:
  start   创建一次智能体编排运行记录，返回 runId
          --title <text>        任务标题（必填）
          --prompt <text>       任务提示词或交接说明
          --client <id>         客户端标识（默认自动识别，如 opencode）
          --model <id>          模型 ID（可选）
          --thinking <level>    思考等级（默认 high）
          --workspace <path>    工作区目录（默认当前目录）
          --session <id>        原生会话 ID（默认读取 OPENCODE_SESSION_ID）

  event   向指定运行记录追加一条标准事件
          --run <id>            运行 ID（必填）
          --type <type>         session_ready | delta_text | tool_call | decision_needed
          --channel <ch>        text | thinking（仅 delta_text 使用，默认 text）
          --text <text>         事件内容或说明
          --tool <name>         工具名称（tool_call 使用）
          --target <path>       目标文件或命令（tool_call 使用）
          --session <id>        原生会话 ID（session_ready 使用）
          --question <text>     决策问题（decision_needed 使用）
          --options <json>      决策选项 JSON 数组（decision_needed 使用）

  finish  结束指定运行记录并写入最终摘要
          --run <id>            运行 ID（必填）
          --status <state>      completed | failed | cancelled（默认 completed）
          --summary <text>      最终摘要

  status  查询指定运行记录当前状态
          --run <id>            运行 ID（必填）

连接配置：~/.api-proxy/official/connection.json（由 API Proxy 自动同步）。
`

if (process.argv.length <= 2 || process.argv.includes('--help') || process.argv.includes('-h')) {
  process.stdout.write(HELP)
  process.exit(0)
}

const command = process.argv[2]
const optionSpec = {
  run: { type: 'string' },
  title: { type: 'string' },
  prompt: { type: 'string' },
  client: { type: 'string' },
  model: { type: 'string' },
  thinking: { type: 'string' },
  workspace: { type: 'string' },
  session: { type: 'string' },
  type: { type: 'string' },
  channel: { type: 'string' },
  text: { type: 'string' },
  tool: { type: 'string' },
  target: { type: 'string' },
  question: { type: 'string' },
  options: { type: 'string' },
  status: { type: 'string' },
  summary: { type: 'string' },
  node: { type: 'string' }
}

function detectClient() {
  if (process.env.OPENCODE || process.env.OPENCODE_SESSION_ID) return 'opencode'
  if (process.env.CODEX_THREAD_ID) return 'codex'
  if (process.env.CLAUDECODE || process.env.CLAUDE_CODE) return 'claude'
  return 'opencode'
}

async function readConnection() {
  const filePath = join(homedir(), '.api-proxy', 'official', 'connection.json')
  let raw
  try {
    raw = await readFile(filePath, 'utf8')
  } catch (err) {
    if (err && err.code === 'ENOENT') {
      throw new Error('未找到网关连接配置 ~/.api-proxy/official/connection.json，请先启动 API Proxy 并完成密钥初始化')
    }
    throw new Error(`读取连接配置失败: ${err.message}`)
  }
  let parsed
  try {
    parsed = JSON.parse(raw)
  } catch (err) {
    throw new Error(`解析连接配置失败: ${err.message}`)
  }
  const url = String(parsed.url || '').trim().replace(/\/+$/, '').replace(/\/v1$/, '')
  const key = String(parsed.key || '').trim()
  if (!url || !key) {
    throw new Error('连接配置缺少网关地址或代理密钥，请在 API Proxy 管理台重新保存内置 Skill 设置')
  }
  return { url, key }
}

async function requestGateway(method, path, body) {
  const { url, key } = await readConnection()
  let response
  try {
    response = await fetch(url + path, {
      method,
      redirect: 'error',
      signal: AbortSignal.timeout(15_000),
      headers: {
        Authorization: 'Bearer ' + key,
        ...(body !== undefined ? { 'Content-Type': 'application/json' } : {})
      },
      body: body !== undefined ? JSON.stringify(body) : undefined
    })
  } catch (err) {
    throw new Error(`连接 API Proxy 失败（${url}）：${err.message}`)
  }
  const text = await response.text()
  let data = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = text
    }
  }
  if (!response.ok) {
    const message = data && typeof data === 'object' && data.error ? data.error : `HTTP ${response.status}`
    throw new Error(`网关返回错误：${message}`)
  }
  return data
}

function parseDecisionOptions(raw) {
  if (!raw) return undefined
  let parsed
  try {
    parsed = JSON.parse(raw)
  } catch (err) {
    throw new Error(`--options 不是合法 JSON：${err.message}`)
  }
  if (!Array.isArray(parsed)) {
    throw new Error('--options 必须是 JSON 数组')
  }
  return parsed
}

async function main() {
  const { values } = parseArgs({
    args: process.argv.slice(3),
    options: optionSpec,
    allowPositionals: false
  })

  if (command === 'start') {
    const title = String(values.title || '').trim()
    if (!title) throw new Error('start 缺少必填参数 --title')
    const payload = {
      title,
      source: 'skill',
      client: String(values.client || detectClient()).trim(),
      model: String(values.model || '').trim(),
      thinkingLevel: String(values.thinking || 'high').trim(),
      workspace: String(values.workspace || process.cwd()).trim(),
      prompt: String(values.prompt || '').trim(),
      sessionId: String(values.session || process.env.OPENCODE_SESSION_ID || '').trim()
    }
    const result = await requestGateway('POST', '/v1/agent-flows/runs', payload)
    process.stdout.write(JSON.stringify({ runId: result.run.id, status: result.run.status, client: result.run.client }) + '\n')
    return
  }

  if (command === 'event') {
    const runId = String(values.run || '').trim()
    const type = String(values.type || '').trim()
    if (!runId) throw new Error('event 缺少必填参数 --run')
    if (!type) throw new Error('event 缺少必填参数 --type')
    const payload = {
      nodeId: String(values.node || 'task-1').trim(),
      type,
      channel: values.channel ? String(values.channel).trim() : undefined,
      text: values.text ? String(values.text) : undefined,
      toolName: values.tool ? String(values.tool).trim() : undefined,
      toolTarget: values.target ? String(values.target).trim() : undefined,
      sessionId: values.session ? String(values.session).trim() : undefined
    }
    if (type === 'decision_needed') {
      const question = String(values.question || values.text || '').trim()
      if (!question) throw new Error('decision_needed 需要 --question 或 --text')
      payload.decision = {
        question,
        options: parseDecisionOptions(values.options)
      }
      if (!payload.text) payload.text = question
    }
    const result = await requestGateway('POST', `/v1/agent-flows/runs/${encodeURIComponent(runId)}/events`, payload)
    process.stdout.write(JSON.stringify({ runId, eventId: result.event.id, status: result.run.status }) + '\n')
    return
  }

  if (command === 'finish') {
    const runId = String(values.run || '').trim()
    if (!runId) throw new Error('finish 缺少必填参数 --run')
    const status = String(values.status || 'completed').trim()
    if (!['completed', 'failed', 'cancelled'].includes(status)) {
      throw new Error('--status 仅支持 completed、failed 或 cancelled')
    }
    const payload = {
      nodeId: String(values.node || 'task-1').trim(),
      type: status,
      text: String(values.summary || values.text || '').trim()
    }
    const result = await requestGateway('POST', `/v1/agent-flows/runs/${encodeURIComponent(runId)}/events`, payload)
    process.stdout.write(JSON.stringify({ runId, status: result.run.status, eventId: result.event.id }) + '\n')
    return
  }

  if (command === 'status') {
    const runId = String(values.run || '').trim()
    if (!runId) throw new Error('status 缺少必填参数 --run')
    const result = await requestGateway('GET', `/v1/agent-flows/runs/${encodeURIComponent(runId)}`)
    process.stdout.write(JSON.stringify({
      runId: result.run.id,
      title: result.run.title,
      status: result.run.status,
      eventCount: result.run.eventCount,
      summary: result.run.summary
    }) + '\n')
    return
  }

  throw new Error(`未知子命令：${command}（可用：start、event、finish、status）`)
}

main().catch(err => {
  process.stderr.write(`Error: ${err.message}\n`)
  process.exit(1)
})
