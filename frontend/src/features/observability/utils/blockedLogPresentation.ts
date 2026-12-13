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
  tool_argument: '工具参数'
}

export const parseBlockedLogSnippet = (snippet = ''): BlockedLogSnippet => {
  const lines = snippet.split(/\r?\n/)
  const header = lines[0] || ''
  const mode = /^mode=(mask|audit|block|allow|ai_gate)(?:\s|$)/.exec(header)?.[1]
  if (!mode) return { mode: '', content: snippet }
  const location = /^mode=\w+ source=(\w+) path=(.+)$/.exec(header)
  const source = location?.[1]
  return {
    mode,
    content: lines.slice(1).join('\n'),
    source: source && (sourceLabels[source] || source),
    path: location?.[2]
  }
}

const placeholderPattern = /MASKED_[A-Z0-9_]+_[A-Z2-7]{13}_(?:END|PRESERVE_EXACTLY)/

export const blockedLogHasHiddenSecret = (snippet?: string) => placeholderPattern.test(snippet || '')

export const blockedLogSnippetPreview = (snippet?: string) =>
  parseBlockedLogSnippet(snippet).content.replace(/\s+/g, ' ').trim()

const apiTypeLabels: Record<ContentSafetyAPIType, string> = {
  messages: 'Messages',
  responses: 'Responses',
  chat: 'Chat',
  gemini: 'Gemini'
}

const apiTypeColors: Record<ContentSafetyAPIType, string> = {
  messages: 'primary',
  responses: 'secondary',
  chat: 'info',
  gemini: 'success'
}

const blockTypeLabels: Record<BlockedLogType, string> = {
  sensitive_word: '敏感词',
  sensitive_info: '个人信息',
  credential: '凭据',
  dangerous_cmd: '危险命令',
  whitelist: '白名单放行',
  dangerous_cmd_ai: '危险命令·AI 拦截',
  dangerous_cmd_allow: '危险命令·AI 放行',
  semantic_observe: '工具语义观察（历史）',
  allowlist: '放行字面量',
  custom_rule: '自定义规则脱敏',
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

export const commandDecisionKey = (conversationId: string, commandHash: string) => `${conversationId}\0${commandHash}`

export interface BlockedLogGroupDetailState {
  logs: BlockedLogEntry[]
  loading: boolean
  error: string
  loadedAll: boolean
}

export interface DisplayedBlockedLogEntry {
  entry: BlockedLogEntry
  snippet: BlockedLogSnippet
  repeatKey: string
  repeatCount: number
  repeated: boolean
}

export const groupIdentityLabel = (group: {
  conversationId?: string
  latestLog?: BlockedLogEntry
}) => {
  if (group.conversationId) return group.conversationId
  if (group.latestLog?.requestId) return '旧记录（按请求保留）'
  return '旧记录（未关联）'
}

export const groupAriaLabel = (group: { conversationId?: string; latestLog?: BlockedLogEntry; count: number }, expanded: boolean) =>
  `${groupIdentityLabel(group)}，${group.count} 条记录，${expanded ? '已展开' : '已折叠'}`

export const formatBlockedLogTime = (value?: string) => formatDateTimeOr(value)

export interface RepeatedBlockedLogGroup {
  key: string
  entry: BlockedLogEntry
  snippet: BlockedLogSnippet
  entries: BlockedLogEntry[]
}

// 相同脱敏摘要不代表同一份凭据：这里只折叠显示，展开后仍可逐条查看和删除。
// 保留来源路径、处置模式、规则、模型与渠道的差异，危险命令裁决始终独立展示。
export const groupRepeatedBlockedLogs = (entries: readonly BlockedLogEntry[]): RepeatedBlockedLogGroup[] => {
  const groups = new Map<string, RepeatedBlockedLogGroup>()
  for (const entry of entries) {
    const snippet = parseBlockedLogSnippet(entry.promptSnippet)
    const { mode, content } = snippet
    const canFold = Boolean(entry.conversationId && content.trim()) &&
      (mode === 'mask' || mode === 'audit') && !entry.command && !entry.aiReview &&
      ['credential', 'sensitive_info', 'custom_rule'].includes(entry.blockType)
    const key = canFold
      ? JSON.stringify([
        entry.conversationId, entry.apiType, entry.blockType, entry.ruleName || '',
        entry.model || '', entry.channelName || '', entry.promptSnippet
      ])
      : `record:${entry.id}`
    const group = groups.get(key)
    if (group) group.entries.push(entry)
    else groups.set(key, { key, entry, snippet, entries: [entry] })
  }
  return [...groups.values()]
}
