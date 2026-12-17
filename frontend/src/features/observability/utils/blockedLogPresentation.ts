/**
 * 拦截记录的摘要、标签与重复片段展示。
 * 折叠仅作用于已加载的脱敏审计记录，保留每次请求，不能据此判断敏感原文相同。
 */
import type { BlockedLogEntry } from '@/types/logs'
import type { BlockedLogType, ContentSafetyAPIType } from '@/types'
import { formatDateTimeOr } from '@/shared/utils/datetime'

export interface BlockedLogSnippet {
  mode: string
  content: string
  source?: string
  path?: string
}

const sourceLabels: Record<string, string> = {
  user: '用户输入',
  system: '系统消息',
  assistant: '助手消息',
  tool_result: '工具输出',
  tool_argument: '工具参数',
  session_mapping: '会话映射'
}

// 首行是 `mode=<值> source=<值> path=<值>` 形式的固定元数据，这里逐项解析，
// 不要求同时写出 source 与 path；不认识的首行仍按完整文本展示，保持旧记录可读。
export const parseBlockedLogSnippet = (snippet = ''): BlockedLogSnippet => {
  const lines = snippet.split(/\r?\n/)
  const header = lines[0] || ''
  const mode = /^mode=(mask|audit|block|allow|allowlist|ai_gate|restore_miss)(?:\s|$)/.exec(header)?.[1]
  if (!mode || lines.length === 1) return { mode: '', content: snippet }
  const source = /\ssource=(\w+)/.exec(header)?.[1]
  return {
    mode,
    content: lines.slice(1).join('\n'),
    source: source && (Object.prototype.hasOwnProperty.call(sourceLabels, source) ? sourceLabels[source] : source),
    path: /\spath=(.+)$/.exec(header)?.[1]
  }
}

export const blockedLogSnippetPreview = (snippet?: string) =>
  parseBlockedLogSnippet(snippet).content.replace(/\s+/g, ' ').trim()

const apiTypeLabels: Record<ContentSafetyAPIType, string> = {
  messages: 'Messages',
  responses: 'Responses',
  chat: 'Chat',
  gemini: 'Gemini',
  images: 'Images'
}

const apiTypeColors: Record<ContentSafetyAPIType, string> = {
  messages: 'primary',
  responses: 'secondary',
  chat: 'info',
  gemini: 'success',
  images: 'warning'
}

export const contentSafetyApiTypes: readonly ContentSafetyAPIType[] = [
  'messages',
  'responses',
  'chat',
  'gemini',
  'images'
]

const blockTypeLabels: Record<BlockedLogType, string> = {
  sensitive_word: '敏感词',
  sensitive_info: '个人信息',
  credential: '凭据',
  dangerous_cmd: '危险命令',
  whitelist: '白名单放行',
  dangerous_cmd_ai: '危险命令·AI 拦截',
  dangerous_cmd_allow: '危险命令·AI 放行',
  semantic_observe: '工具语义观察（历史）',
  allowlist: '放行列表放行',
  custom_rule: '自定义规则',
  restore_miss: '还原未命中'
}

const blockTypeColors: Record<BlockedLogType, string> = {
  sensitive_word: 'error',
  sensitive_info: 'warning',
  credential: 'error',
  dangerous_cmd: 'error',
  whitelist: 'success',
  dangerous_cmd_ai: 'error',
  dangerous_cmd_allow: 'success',
  semantic_observe: 'info',
  allowlist: 'success',
  custom_rule: 'warning',
  restore_miss: 'warning'
}

const ruleLabels: Record<string, string> = {
  pornography: '色情',
  gambling: '赌博',
  drugs: '毒品',
  violence_terror: '暴力与恐怖',
  political: '政治敏感',
  illegal_crime: '违法犯罪',
  custom: '自定义敏感词',
  api_key: 'API Key',
  named_secret: '密码与命名密钥',
  private_key: 'PEM 私钥',
  connection_string: '数据库连接串',
  high_entropy: '高熵环境变量值',
  phone: '手机号',
  id_card: '身份证号',
  email: '邮箱',
  ip_address: 'IP 地址',
  bank_card: '银行卡号',
  known_sensitive_immutable: '不可改写片段命中已知敏感值',
  allowlist_exact: '放行列表·精确值',
  allowlist_wildcard: '放行列表·通配模式',
  destructive: '破坏性命令',
  download_execute: '远程下载执行',
  reverse_shell: '反弹 Shell',
  privilege_escalation: '权限提升',
  environment_tampering: '环境变量篡改'
}

export const apiTypeLabel = (value: ContentSafetyAPIType) => apiTypeLabels[value]
export const apiTypeColor = (value: ContentSafetyAPIType) => apiTypeColors[value]
export const blockTypeLabel = (value: BlockedLogType) => blockTypeLabels[value]
export const blockTypeColor = (value: BlockedLogType) => blockTypeColors[value]
export const ruleLabel = (value?: string) => (value ? ruleLabels[value] || value : '--')

export const isDangerousCmdType = (value: BlockedLogType) =>
  value === 'dangerous_cmd' || value === 'dangerous_cmd_ai' || value === 'dangerous_cmd_allow'

const actions = {
  blocked: '已阻断',
  masked: '已脱敏',
  audited: '仅记录，未改写',
  allowed: '已放行',
  unmodified: '未完成脱敏'
}

export const dispositionLabel = (entry: BlockedLogEntry) => {
  const stage = entry.stage === 'response' ? '响应' : entry.stage === 'request' ? '请求' : ''
  const action = entry.actualAction && actions[entry.actualAction]
  if (action) return stage ? `${stage} · ${action}` : action
  const mode = parseBlockedLogSnippet(entry.promptSnippet).mode
  if (mode === 'block') return '已阻断'
  if (mode === 'allow' || mode === 'allowlist') return '已放行'
  if (mode === 'restore_miss') return '未还原'
  if (mode === 'mask') return '脱敏模式（实际动作未记录）'
  return '实际动作未记录'
}

export const hasSensitiveValue = (entry: BlockedLogEntry) =>
  ['credential', 'sensitive_info', 'custom_rule'].includes(entry.blockType)

export const revealSecretFieldLabel = (action?: BlockedLogEntry['actualAction']) => {
  if (action === 'masked') return '脱敏原文'
  if (action === 'blocked') return '拦截原文'
  return '命中原文'
}

export const revealSecretActionLabel = (action?: BlockedLogEntry['actualAction']) =>
  `查看${revealSecretFieldLabel(action)}`

export const commandDecisionKey = (conversationId: string, commandHash: string) => `${conversationId}\0${commandHash}`

export interface BlockedLogGroupDetailState {
  logs: BlockedLogEntry[]
  loading: boolean
  error: string
  total: number
}

export interface DisplayedBlockedLogEntry {
  entry: BlockedLogEntry
  snippet: BlockedLogSnippet
}

export const groupIdentityLabel = (group: { conversationId?: string; latestLog?: BlockedLogEntry }) => {
  if (group.conversationId) return group.conversationId
  if (group.latestLog?.requestId) return '旧记录（按请求保留）'
  return '旧记录（未关联）'
}

export const groupAriaLabel = (
  group: { conversationId?: string; latestLog?: BlockedLogEntry; count: number },
  expanded: boolean
) => `${groupIdentityLabel(group)}，${group.count} 条记录，${expanded ? '已展开' : '已折叠'}`

export const formatBlockedLogTime = (value?: string) => formatDateTimeOr(value)
