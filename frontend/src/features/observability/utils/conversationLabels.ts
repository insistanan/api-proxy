import { logProtocolOptions } from '@/features/observability/utils/logFilters'
import type { LogConversationSummary } from '@/types/logs'

const typeItems = logProtocolOptions()
export const entryLabel = (kind?: string) =>
  typeItems.find(item => item.value === kind?.toLowerCase())?.title || kind || '未知协议'
export const conversationTitle = (group: LogConversationSummary) =>
  group.name || group.title || group.latest.promptPreview || `会话 ${group.key.slice(-12)}`
export const clientLabel = (client?: string) => {
  if (!client) return '未知客户端'
  if (/codex/i.test(client)) return 'Codex'
  if (/claude-cli|claude-code/i.test(client)) return 'Claude Code'
  if (/opencode/i.test(client)) return 'OpenCode'
  return client
}
