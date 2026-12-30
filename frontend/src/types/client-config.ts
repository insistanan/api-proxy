// 客户端配置页共用的配置类型。

export interface AntigravitySettings {
  revision: string
  path: string
  exists: boolean
  writable: boolean
  settings: Record<string, unknown>
}

// ============== 全局提示词（客户端配置页"全局提示词"卡片） ==============

/** 支持全局提示词管理的智能体标识（与后端 agentPromptSpecs 白名单对应） */
export type AgentPromptAgent = 'claude-code' | 'codex' | 'opencode' | 'pi' | 'pi-roam' | 'dsh' | 'antigravity'

/** POST /api/settings/agent-prompts/apply-all 的单个智能体结果 */
export interface AgentPromptApplyResult {
  agent: AgentPromptAgent
  displayName: string
  path: string
  success: boolean
  /** 替换已提交但收尾失败（如备份清理报错）时为 true，应核对实际文件而非盲目重试 */
  committed?: boolean
  /** 失败原因（成功时不返回） */
  error?: string
}

/** POST /api/settings/agent-prompts/apply-all 的响应 */
export interface AgentPromptApplyAllResult {
  /** 全部智能体都写入成功时为 true */
  success: boolean
  results: AgentPromptApplyResult[]
}

/** GET /api/settings/agent-prompt/:agent 的响应 */
export interface AgentPromptFile {
  revision: string
  agent: AgentPromptAgent
  displayName: string
  /** 提示词文件绝对路径 */
  path: string
  /** 文件是否已存在（不存在不算错误，首次保存时创建） */
  exists: boolean
  /** 目标可写性探测结果（只读 / 权限不足时为 false） */
  writable: boolean
  /** 提示词正文（不存在为空串） */
  content: string
  sizeBytes: number
  /** 文件修改时间（Unix 毫秒，不存在为 0） */
  updatedAt: number
  /** 读取失败原因（如权限不足；空串表示读取成功或文件不存在） */
  readError?: string
}

// ============== CLI 工具版本检测（客户端配置页顶部横幅） ==============

/** GET /api/tools/:tool/version 的响应 */
export interface ToolVersionInfo {
  tool: string
  displayName: string
  /** 当前已安装版本，空 = 未安装 */
  current: string
  currentError: string
  /** 官方最新版本（npm 或 changelog），空 = 未知 */
  latest: string
  latestError: string
  /** 当前平台的安装/升级命令 */
  installCmd: string
  /** 结果生成时间（Unix 毫秒） */
  detectedAt: number
}

export type OpenCodeProtocol = 'chat' | 'responses' | 'messages' | 'gemini' | 'custom'

/** OpenCode 配置代际：v2 为原生 providers/package/settings，v1 为兼容格式 */
export type OpenCodeConfigFormat = 'v1' | 'v2'

export interface OpenCodeVariant {
  reasoningEffort: string
}

export interface OpenCodeModel {
  key: string
  apiModelId: string
  name: string
  contextLimit: number
  inputLimit: number
  outputLimit: number
  /** 默认思考等级；V2 写入模型 settings.reasoningEffort，V1 写入 options.reasoningEffort */
  defaultReasoningEffort: string
  thinkingSignature?: 'inherit' | 'allow' | 'require'
  options: Record<string, unknown>
  variants?: Record<string, OpenCodeVariant>
}

export interface OpenCodeProvider {
  id: string
  name: string
  protocol: OpenCodeProtocol
  npm: string
  baseUrl: string
  apiKeyMasked: string
  apiKeyPresent: boolean
  headers: Record<string, string>
  options: Record<string, unknown>
  models: OpenCodeModel[]
}

export interface OpenCodeConfig {
  revision: string
  path: string
  exists: boolean
  jsonc: boolean
  /** 文件当前代际 */
  format: OpenCodeConfigFormat
  /** 保存时实际写入的代际，由已安装的 OpenCode 主版本决定 */
  writeFormat: OpenCodeConfigFormat
  model: string
  smallModel: string
  providers: OpenCodeProvider[]
}

export interface SaveOpenCodeProvider extends Omit<OpenCodeProvider, 'apiKeyMasked' | 'apiKeyPresent'> {
  apiKeyAction: 'keep' | 'replace' | 'remove'
  apiKey?: string
}

export interface ClaudeCodeModelDefault {
  family: string
  model: string
  name: string
  /** 只表示模型标识的 [1m] 后缀，不代表实际窗口。 */
  supports1M: boolean
}

export interface ClaudeCodeRuntime {
  model: string
  effortLevel: string
  subagentModel: string
  maxContextTokens: string
  autoCompactWindow: string
  autoCompactPercent: string
  readonly compactDefaultPending?: boolean
  readonly nativeCompactWindow?: boolean
  disable1M: boolean
  disableTraffic: boolean
  disableTelemetry: boolean
  disableErrors: boolean
  disableFeedback: boolean
  disableSurvey: boolean
  disableMarketplace: boolean
  disableTitle: boolean
  disableSuggestions: boolean
  disableAttribution: boolean
  readonly privacyDefaultsPending?: boolean
}

export interface ClaudeCodeSettings {
  revision: string
  path: string
  exists: boolean
  jsonc: boolean
  baseUrl: string
  credentialKind: 'authToken' | 'apiKey'
  credentialMasked: string
  credentialPresent: boolean
  fastMode: boolean
  skipFastModeOrgCheck: boolean
  skipLogin: boolean
  modelDefaults: ClaudeCodeModelDefault[]
  runtime: ClaudeCodeRuntime
  modelOverride: string
  effortOverride: string
  compactDisabled: boolean
}

export interface SaveClaudeCodeSettings extends Pick<
  ClaudeCodeSettings,
  'baseUrl' | 'credentialKind' | 'fastMode' | 'skipFastModeOrgCheck' | 'skipLogin' | 'modelDefaults' | 'revision'
> {
  runtime?: Partial<ClaudeCodeRuntime>
  credentialAction: 'keep' | 'replace' | 'remove'
  credential?: string
}

export interface CodexProvider {
  id: string
  name: string
  baseUrl: string
}

/** models.json 中已登记的模型条目视图（builtin=true 表示内置模型的复制品） */
export interface CodexCatalogModel {
  slug: string
  displayName: string
  description: string
  supportsImage: boolean
  supportsFast: boolean
  supportsPersistent: boolean
  contextWindow: number
  defaultReasoningLevel: string
  reasoningLevels: string[]
  supportsSearchTool: boolean
  priority: number
  visibility: string
  builtin: boolean
  /** 内置条目是否被用户改过（改过后同步时保留） */
  builtinModified: boolean
}

export interface CodexRuntimeSettings {
  daemonAutoStart: boolean
  statsigGates: boolean
  analyticsEnabled: boolean
  feedbackEnabled: boolean
  otelEnabled: boolean
  updateCheckEnabled: boolean
}

export interface CodexSettings {
  catalogRevision: string
  revision: string
  configPath: string
  configExists: boolean
  authPath: string
  authExists: boolean
  modelsPath: string
  modelsExists: boolean
  activeProvider: string
  selectedProvider: string
  providers: CodexProvider[]
  apiKeyMasked: string
  apiKeyPresent: boolean
  runtime: CodexRuntimeSettings
  model: string
  modelCatalogJson: string
  externalCatalog: boolean
  modelReasoningEffort: string
  serviceTier: string
  catalogModels: CodexCatalogModel[]
  /** 动态获取的 Codex 内置模型清单（codex debug models） */
  builtinModels: CodexCatalogModel[]
  /** 与当前 Codex 内置清单不一致、可同步的内置条目数 */
  builtinUpdateCount: number
  modelsError: string
  builtinError: string
}

export interface SaveCodexSettings {
  revision: string
  provider: string
  baseUrl: string
  apiKeyAction: 'keep' | 'replace' | 'remove'
  apiKey?: string
  setActive?: boolean
  runtime?: CodexRuntimeSettings
}

export interface SaveCodexModelCatalog {
  revision: string
  action: 'upsert' | 'delete' | 'setDefault' | 'syncBuiltin' | 'resetBuiltin' | 'enableCatalog'
  slug: string
  displayName?: string
  description?: string
  supportsImage?: boolean
  supportsFast?: boolean
  supportsPersistent?: boolean
  contextWindow?: number
  defaultReasoningLevel?: string
  /** setDefault 可选：写入根级 model_reasoning_effort */
  reasoningEffort?: string
  /** setDefault 可选：删除根级 model_reasoning_effort，与 reasoningEffort 互斥 */
  clearReasoningEffort?: boolean
  /** setDefault 可选：写入根级 service_tier（如 fast） */
  serviceTier?: string
  /** setDefault 可选：删除根级 service_tier，与 serviceTier 互斥 */
  clearServiceTier?: boolean
}

// ============== pi-agent 配置管理类型 ==============

export type PiAgentFileKind = 'models.json' | 'auth.json' | 'settings.json'

export interface PiAgentFileStatus {
  path: string
  exists: boolean
  writable: boolean
  revision: string
}

export interface PiAgentStatus {
  configDir: string
  exists: boolean
  writable: boolean
  files: Record<PiAgentFileKind, PiAgentFileStatus>
}

export interface PiAgentModelCost {
  input: number
  output: number
  cacheRead: number
  cacheWrite: number
}

export interface PiAgentModel {
  id: string
  name?: string
  api?: string
  baseUrl?: string
  reasoning?: boolean | null
  thinkingLevelMap?: Record<string, string | null>
  input?: string[]
  contextWindow?: number | null
  maxTokens?: number | null
  cost?: PiAgentModelCost
  headers?: Record<string, string>
  compat?: Record<string, unknown>
}

export interface PiAgentProvider {
  id: string
  name?: string
  api?: string
  baseUrl?: string
  authHeader?: boolean | null
  headers?: Record<string, string>
  compat?: Record<string, unknown>
  models?: PiAgentModel[]
  modelOverrides?: Record<string, unknown>
  hasOAuth?: boolean
  apiKeyMasked?: string
  apiKeyPresent?: boolean
}

export interface PiAgentProvidersResponse {
  revision: string
  providers: PiAgentProvider[]
  rawExists: boolean
}

export interface PiAgentModelSettings {
  defaultProvider: string
  defaultModel: string
  defaultThinkingLevel: string
  enabledModels: string[]
}

export interface PiAgentModelSettingsResponse {
  revision: string
  settings: PiAgentModelSettings
}

export interface PiAgentProbeResult {
  success: boolean
  latencyMs?: number
  statusCode?: number
  error?: string
}

export interface PiAgentDiscoverResult {
  success: boolean
  models?: string[]
  method?: string
  error?: string
}

// ============== Pi Roam 配置管理类型 ==============

export interface PiRoamInstanceStatus {
  name: string
  configDir: string
  exists: boolean
  writable: boolean
  modelsPath: string
  modelsExists: boolean
  modelsRevision: string
}

export interface PiRoamStatus {
  sharedDir: string
  sharedAgentsPath: string
  sharedMCPPath: string
  sharedSkillsDir: string
  sharedExists: boolean
  sharedWritable: boolean
  instances: PiRoamInstanceStatus[]
  defaultInstance: string
  instanceNameRules: string
}

/** Pi Roam provider 与 Pi 共用 models.json 结构，额外支持 radius OAuth。 */
export interface PiRoamProvider extends PiAgentProvider {
  oauth?: string
}

export interface PiRoamProvidersResponse {
  instance: string
  revision: string
  providers: PiRoamProvider[]
  rawExists: boolean
}

export interface PiRoamValidateResult {
  valid: boolean
  errors: string[]
}

// ============== DSH 配置类型 ==============

export interface DSHModel {
  id: string
  name?: string
  input?: string[]
  reasoningEfforts?: Record<string, string | null> | false
  contextWindow?: number | null
  maxTokens?: number | null
}

export interface DSHProvider {
  apiKeyEnv?: string
  /** 仅用于编辑态；后端 GET 永远不会返回明文。 */
  apiKey?: string
  apiKeyMasked?: string
  apiKeyPresent?: boolean
  apiKeyAction?: 'keep' | 'replace' | 'remove'
  api?: string
  baseURL?: string
  displayName?: string
  models?: DSHModel[]
}

export interface DSHCredentialStatus {
  reference: string
  apiKeyMasked: string
  apiKeyPresent: boolean
  writable: boolean
}

export interface DSHDefaultModel {
  provider: string
  model: string
}

export interface DSHSettings {
  revision: string
  dshHome: string
  path: string
  credentialsPath: string
  exists: boolean
  writable: boolean
  providers: Record<string, DSHProvider>
  providerKeys: string[]
  credentials: Record<string, DSHCredentialStatus>
  defaultModel: DSHDefaultModel | null
  theme: string
}

export interface DSHCredentialUpdate {
  action: 'keep' | 'replace' | 'remove'
  apiKey?: string
}

export interface SaveDSHSettings {
  revision: string
  providers: Record<string, DSHProvider>
  providerKeys?: string[]
  defaultModel: DSHDefaultModel | null
  credentialUpdates?: Record<string, DSHCredentialUpdate>
}
