import type { ApiTab } from '@/types'

export interface ProtocolDefaults {
  /** 上下文窗口（tokens） */
  contextLimit: number
  /** 最大输出（tokens） */
  outputLimit: number
  /** 最大输入（tokens），OpenCode 用 */
  inputLimit: number
}

const DEFAULT_LIMITS: ProtocolDefaults = { contextLimit: 220000, outputLimit: 32000, inputLimit: 200000 }

export const PROTOCOL_DEFAULTS: Record<ApiTab, ProtocolDefaults> = {
  messages: { ...DEFAULT_LIMITS },
  responses: { ...DEFAULT_LIMITS },
  gemini: { contextLimit: 1000000, outputLimit: 65536, inputLimit: 900000 },
  chat: { ...DEFAULT_LIMITS },
  images: { ...DEFAULT_LIMITS },
  // 透传协议没有统一的上下文窗口，沿用通用限额。
  embeddings: { ...DEFAULT_LIMITS },
  decisions: { ...DEFAULT_LIMITS }
}
