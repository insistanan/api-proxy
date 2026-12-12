// 应用设置与内容安全类型。
import type { ApiTab } from '@/types/channel'

export interface ModelSuggestion {
  name: string
  protocols: ApiTab[]
}

export interface AppSettings {
  configReload?: { revision: string; lastAttempt: string; lastSuccess: string; error?: string }
  network: {
    upstreamProxyUrl: string
    upstreamProxyEnabled: boolean
  }
  ai: GlobalAISettings
  contentSafety: ContentSafetySettings
  disguise: DisguiseSettings
  gateway: GatewaySettings
  /** 通用提示词版本库：可一键写入各智能体客户端的全局提示词文件 */
  prompts: PromptSettings
  /** 项目 Skills 目录与 Git 同步设置 */
  extensions?: ExtensionsSettings
}

export interface GlobalAISettings {
  enabled: boolean
  protocol: 'messages' | 'responses' | 'chat' | 'gemini'
  channelId: string
  model: string
  retryOnFailure: boolean
}

export interface AIChannelOption {
  kind: string
  id: string
  name: string
  defaultModel: string
  models: string[]
  poolId: string
  poolName: string
}

export interface ScheduleSettings {
  fingerprint: { enabled: boolean; intervalMinutes: number; topN: number; protocols: Array<'messages' | 'responses' | 'gemini' | 'chat'> }
  extractionMinutes: number
  insightsPollSeconds: number
  reviewIdleMinutes: number
  chatActiveMinutes: number
  chatJitterPercent: number
  chatActiveWindowMinutes: number
  chatActiveRounds: number
  chatAwaySpeech: boolean
  disguiseSyncMinutes: number
  skillsRepairMinutes: number
  skillsCollectMinutes: number
  channelLifecycleMinutes: number
  deprecatedCleanupHours: number
  conversationCleanupMinutes: number
  sessionCleanupMinutes: number
  safetyHistoryCleanupMinutes: number
  sensitiveMappingCleanupHours: number
  metricsCleanupHours: number
  logCleanupMinutes: number
  fingerprintCleanupHours: number
  performanceScoreSeconds: number
  forestSyncSeconds: number
}

export interface CacheKeepaliveSchedule {
  protocol: 'messages' | 'responses' | 'chat' | 'gemini'
  channelId: string
  channelName: string
  enabled: boolean
  paused: boolean
  intervalSeconds: number
  maxAttempts: number
  maxIdleMinutes: number
}

export interface ScheduleConfig extends ScheduleSettings {
  chatEnabled: boolean
  chatTimedSpeech: boolean
  chatIntervalMinutes: number
  reviewAutoEnabled: boolean
  disguiseAutoUpdate: boolean
  cacheKeepalives: CacheKeepaliveSchedule[]
}

export interface FingerprintScheduleStatus {
  running: boolean
  lastRunAt: number
  nextRunAt: number
  lastError: string
  checked: number
}

/** 项目 Skills 目录与 Git 仓库 */
export interface ExtensionsSettings {
  skillsDir: string
  skillsRepoUrl: string
}

export interface ExtensionsGitStatus {
  migration?: { source: string; target: string; stage: string; recordPath: string }
  exportFiles?: string[]
  exportExcluded?: { path: string; reason: string }[]
  exportRevision?: string
  exportError?: string
  gitAvailable: boolean
  skillsDir: string
  repoUrl: string
  dirExists: boolean
  isGitRepo: boolean
  branch?: string
  remoteUrl?: string
  dirty: boolean
  changedFiles?: string[]
  changeGroups?: Array<{
    skill?: string
    files: Array<{ path: string; kind: 'added' | 'modified' | 'deleted' | 'conflict' }>
  }>
  ahead: number
  behind: number
  hasCommits: boolean
  error?: string
}

export interface ExtensionsGitSyncResponse {
  status: ExtensionsGitStatus
  message?: string
  skillsReport?: {
    synced: number
    removed: number
    skipped: number
    errors?: string[]
  }
}

/** 通用提示词版本库 */
export interface PromptSettings {
  /** 全部版本条目 */
  entries: PromptEntry[]
  /** 当前生效版本号；空串表示尚未指定（一键写入时前端提示用户去设置） */
  activeVersion: string
}

/** 一个通用提示词版本 */
export interface PromptEntry {
  /** 版本号（用户填写，库内唯一，如 v1、2026-09） */
  version: string
  /** 备注说明（可选） */
  note: string
  /** 提示词正文 */
  content: string
  /** 后端保存时刷新的毫秒时间戳 */
  updatedAt: number
}

/** 客户端伪装版本设置 */
export interface DisguiseSettings {
  /** 自定义 Claude Code 伪装版本号，为空表示跟随最新或内置默认值 */
  claudeCodeVersion: string
  /** 自定义 Codex CLI 伪装版本号，为空表示跟随最新或内置默认值 */
  codexVersion: string
  /** 自定义 Antigravity 伪装版本号，为空时跟随官方发行版或内置版本 */
  antigravityVersion: string
  /** 自定义 OpenCode 伪装版本号，为空时跟随 npm 或内置版本 */
  opencodeVersion: string
  /** 是否定时从 npm registry 自动同步最新版本（默认 true，仅 Claude Code / Codex 生效） */
  autoUpdateFromRegistry: boolean
  /** 自定义 Agent 身份开场白正则（Go 语法），与内置规则叠加生效 */
  identityPatterns?: string[]
}

/** 请求、日志与存储策略 */
export interface GatewaySettings {
  enableRequestLogs: boolean
  enableResponseLogs: boolean
  logCaptureMode: 'metadata' | 'bounded'
  logBodyLimitKB: number
  logRetentionDays: number
  logBudgetMB: number
  requestTimeout: number
  responseHeaderTimeout: number
  streamIdleTimeout: number
  /** 正文逐字输出期间的空闲超时，不超过 streamIdleTimeout */
  streamContentIdleTimeout: number
  maxRequestBodySizeMB: number
  metricsRetentionDays: number
  historyCacheMB: number
  enableCORS: boolean
  corsOrigin: string
}

/** 支持全局伪装的入口协议 */
export type ClientDisguiseProtocol = 'messages' | 'responses' | 'chat' | 'gemini'

/** 全局伪装身份 */
export type ClientDisguiseIdentity = 'off' | 'claude-code' | 'codex' | 'antigravity' | 'opencode'

/** 支持全局伪装的入口协议及展示名 */
export const CLIENT_DISGUISE_PROTOCOLS: ClientDisguiseProtocol[] = ['messages', 'responses', 'chat', 'gemini']
export const CLIENT_DISGUISE_PROTOCOL_LABELS: Record<ClientDisguiseProtocol, string> = {
  messages: 'Messages',
  responses: 'Responses',
  chat: 'Chat',
  gemini: 'Gemini'
}

export const CLIENT_IDENTITY_OPTIONS: Array<{ label: string; value: ClientDisguiseIdentity }> = [
  { label: '关闭伪装', value: 'off' },
  { label: 'Claude Code', value: 'claude-code' },
  { label: 'Codex CLI', value: 'codex' },
  { label: 'Antigravity', value: 'antigravity' },
  { label: 'OpenCode', value: 'opencode' }
]

export function clientIdentityLabel(identity: ClientDisguiseIdentity): string {
  return CLIENT_IDENTITY_OPTIONS.find(option => option.value === identity)?.label ?? '关闭伪装'
}

export interface ClientDisguiseStatus {
  /** 各入口协议当前选择的身份 */
  identitiesByProtocol: Record<ClientDisguiseProtocol, ClientDisguiseIdentity>
  effectiveClaudeVersion: string
  effectiveCodexVersion: string
  effectiveAntigravityVersion: string
  effectiveOpenCodeVersion: string
  latestClaudeVersion: string
  latestCodexVersion: string
  /** 从 Antigravity 官方 GitHub Releases 检测到的 CLI 最新版本 */
  latestAntigravityVersion: string
  latestOpenCodeVersion: string
  antigravityPrompt: { version: string; source: string }
  /** 当前后端生效的自定义身份指纹正则 */
  customIdentityPatterns?: string[]
  /** 后端内置的身份指纹正则（用于悬浮提示展示，与后端保持一致） */
  builtinIdentityPatterns?: string[]
  sync: {
    syncing: boolean
    lastAttemptAt: number
    claudeLastSuccessAt: number
    codexLastSuccessAt: number
    antigravityLastSuccessAt: number
    opencodeLastSuccessAt: number
    claudeError: string
    codexError: string
    antigravityError: string
    opencodeError: string
    antigravityPromptError: string
    antigravityPromptLastSuccessAt: number
  }
}

export interface ContentSafetySettings {
  enabled: boolean
  sensitiveData: {
    mode: 'block' | 'mask'
  }
  sensitiveWord: {
    enabled: boolean
    pornographyEnabled: boolean
    gamblingEnabled: boolean
    drugsEnabled: boolean
    violenceTerrorEnabled: boolean
    politicalEnabled: boolean
    illegalCrimeEnabled: boolean
    customWords: string[]
  }
  sensitiveInfo: {
    enabled: boolean
    mode: ContentSafetyMode
    enabledRules: SensitiveInfoRule[]
    ipMaskScope: SensitiveInfoIPMaskScope
  }
  credential: {
    enabled: boolean
    enabledRules: CredentialRule[]
  }
  dangerousCmd: {
    enabled: boolean
    enabledRules: DangerousCommandRule[]
    aiGate: DangerousCmdAIGateSettings
  }
  whitelist: {
    enabled: boolean
    toolNames: string[]
  }
  /** 字符串级放行字面量：条目与命中片段完全相等时跳过全部检测 */
  allowlist: {
    enabled: boolean
    entries: string[]
  }
  /** 自定义检测规则：正则命中走可逆脱敏（仅 mask 模式参与） */
  customRules: {
    enabled: boolean
    rules: CustomRuleItem[]
  }
}

/** 一条用户自定义的正则检测规则 */
export interface CustomRuleItem {
  name: string
  /** 占位符类型前缀，[A-Z0-9_]{1,16} */
  type: string
  /** Go RE2 正则 */
  pattern: string
}

/** 危险命令 AI 闸门：命中后先查会话白/黑名单，再由代理调用大模型渠道二次判断 */
export interface DangerousCmdAIGateSettings {
  enabled: boolean
  /** 旧配置未提供时按对话 API 处理 */
  protocol?: 'chat' | 'decisions' | 'systemone'
  /** 空串使用渠道默认模型；显式模型优先于渠道默认值 */
  model?: string
  /** 判断渠道稳定 ID；空串表示在所选协议的渠道池内自动挑选 */
  channelId: string
  /** 用户决定窗口秒数（3-120，默认 10） */
  waitSeconds: number
}

export type ContentSafetyMode = 'audit' | 'block' | 'mask'
export type SensitiveInfoRule = 'phone' | 'id_card' | 'email' | 'ip_address' | 'bank_card'
export type SensitiveInfoIPMaskScope = 'public' | 'all'
export type CredentialRule = 'api_key' | 'named_secret' | 'private_key' | 'connection_string' | 'high_entropy'
export type DangerousCommandRule =
  | 'destructive'
  | 'download_execute'
  | 'reverse_shell'
  | 'privilege_escalation'
  | 'environment_tampering'
