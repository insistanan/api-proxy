import type { Channel, ChannelDashboardResponse, UpstreamProtocol } from '@/types'
import type { ConversationProtocol } from '@/features/channels'

export type DirectChannelTarget = 'claude-code' | 'codex' | 'opencode' | 'pi' | 'dsh'

export interface DirectChannelOption {
  id: string
  name: string
  index: number
  serviceType: UpstreamProtocol
  useFullUrl: boolean
  baseUrls: string[]
  apiKeys: string[]
  apiKeyNames: Record<string, string>
}

export interface DirectChannelSelection {
  protocol: ConversationProtocol
  channel: DirectChannelOption
  baseUrl: string
  apiKey: string
}

/** 入口协议对应的原生上游协议；跨协议转换渠道不能直连。 */
export const NATIVE_UPSTREAM_PROTOCOL: Record<ConversationProtocol, UpstreamProtocol> = {
  messages: 'claude',
  responses: 'responses',
  gemini: 'gemini',
  chat: 'openai'
}

function enabledBaseUrls(channel: Channel): string[] {
  const configured = channel.baseUrls?.length ? channel.baseUrls : (channel.baseUrl ? [channel.baseUrl] : [])
  const disabled = new Set((channel.disabledBaseUrls ?? []).map(url => url.trim()))
  const result: string[] = []
  const seen = new Set<string>()
  for (const raw of configured) {
    const url = raw.trim()
    if (!url || disabled.has(url) || seen.has(url)) continue
    seen.add(url)
    result.push(url)
  }
  return result
}

function enabledApiKeys(channel: Channel): string[] {
  const disabled = new Set(channel.disabledApiKeys ?? [])
  const result: string[] = []
  const seen = new Set<string>()
  for (const key of channel.apiKeys ?? []) {
    if (!key.trim() || disabled.has(key) || seen.has(key)) continue
    seen.add(key)
    result.push(key)
  }
  return result
}

/**
 * 筛选可用于客户端直连的正常渠道：
 * - 非内置免费池、参与常规对话调度
 * - 状态为 active（排除暂停、备用、弃用、已删除）
 * - 熔断器处于正常 closed 状态（排除 open / half_open）
 * - 上游协议与当前入口协议原生一致
 * - 至少有一个启用的上游地址与 API Key
 */
export function filterDirectChannels(
  dashboard: ChannelDashboardResponse,
  protocol: ConversationProtocol
): DirectChannelOption[] {
  const requiredUpstream = NATIVE_UPSTREAM_PROTOCOL[protocol]
  const circuitByIndex = new Map(
    (dashboard.metrics ?? []).map(metric => [metric.channelIndex, metric.circuitState] as const)
  )

  const result: DirectChannelOption[] = []
  for (const channel of dashboard.channels ?? []) {
    if (channel.builtinProvider || channel.excludeFromConversation) continue
    const status = channel.status || 'active'
    if (status !== 'active') continue
    const circuitState = circuitByIndex.get(channel.index)
    if (circuitState && circuitState !== 'closed') continue
    if (channel.serviceType !== requiredUpstream) continue

    const baseUrls = enabledBaseUrls(channel)
    const apiKeys = enabledApiKeys(channel)
    if (!baseUrls.length || !apiKeys.length) continue

    result.push({
      id: channel.id || `${protocol}-${channel.index}`,
      name: channel.name || `渠道 #${channel.index + 1}`,
      index: channel.index,
      serviceType: channel.serviceType,
      useFullUrl: Boolean(channel.useFullUrl),
      baseUrls,
      apiKeys,
      apiKeyNames: channel.apiKeyNames ?? {}
    })
  }
  return result
}

const hasNumericVersionSuffix = (url: string) => /\/v\d+$/.test(url)
const hasGeminiVersionSuffix = (url: string) => /\/v1beta$/i.test(url) || hasNumericVersionSuffix(url)

/** 按目标客户端的 SDK 路径规则整理直连渠道 Base URL。 */
export function formatDirectChannelBaseUrl(
  rawUrl: string,
  target: DirectChannelTarget,
  protocol: ConversationProtocol,
  useFullUrl = false
): string {
  const trimmed = rawUrl.trim().replace(/#$/, '')
  if (!trimmed || useFullUrl) return trimmed
  const clean = trimmed.replace(/\/+$/, '')

  switch (target) {
    case 'claude-code':
      return clean.replace(/\/v1$/, '')
    case 'codex':
      return hasNumericVersionSuffix(clean) ? clean : `${clean}/v1`
    case 'opencode':
      if (protocol === 'gemini') return hasGeminiVersionSuffix(clean) ? clean : `${clean}/v1beta`
      return hasNumericVersionSuffix(clean) ? clean : `${clean}/v1`
    case 'pi':
      if (protocol === 'responses' || protocol === 'chat') {
        return hasNumericVersionSuffix(clean) ? clean : `${clean}/v1`
      }
      if (protocol === 'messages') return clean.replace(/\/v1$/, '')
      return clean.replace(/\/v1beta$/i, '')
    case 'dsh':
      return clean
  }
}

export function maskApiKey(key: string): string {
  const trimmed = key.trim()
  if (trimmed.length <= 8) return `${trimmed.slice(0, 2)}***`
  return `${trimmed.slice(0, 4)}...${trimmed.slice(-4)}`
}
