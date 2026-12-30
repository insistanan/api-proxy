import type { ClaudeCodeModelDefault, ClaudeCodeRuntime } from '@/types'

export const DEFAULT_COMPACT_PERCENT = '85'

export function runtimeChanges(saved: ClaudeCodeRuntime, draft: ClaudeCodeRuntime): Partial<ClaudeCodeRuntime> {
  const changes: Partial<ClaudeCodeRuntime> = Object.fromEntries(
    Object.entries(draft).filter(([key, value]) => saved[key as keyof ClaudeCodeRuntime] !== value)
  )
  // 清除旧固定值时也要提交空比例，区分「跟随客户端」与首次加载的默认比例。
  if (saved.autoCompactWindow && !draft.autoCompactWindow) changes.autoCompactPercent = draft.autoCompactPercent
  return changes
}

export function limitsClaude1M(runtime: ClaudeCodeRuntime) {
  return runtime.disable1M || (runtime.maxContextTokens !== '' && Number(runtime.maxContextTokens) < 1000000)
}

export function compactEstimate(runtime: ClaudeCodeRuntime) {
  const { autoCompactPercent, autoCompactWindow, maxContextTokens, nativeCompactWindow } = runtime
  if (!autoCompactPercent || autoCompactWindow || nativeCompactWindow || !maxContextTokens) return null
  return Math.floor((Number(maxContextTokens) * Number(autoCompactPercent)) / 100)
}

export function claudeWindowError(runtime: ClaudeCodeRuntime, models: ClaudeCodeModelDefault[], override = '') {
  const { maxContextTokens: max, autoCompactWindow: compact, autoCompactPercent: pct } = runtime
  if (max && (!/^\d+$/.test(max) || Number(max) < 1 || Number(max) > 2147483647))
    return '模型上下文应为有效的正整数 Token 数。'
  if (pct && (!/^\d+$/.test(pct) || Number(pct) < 1 || Number(pct) > 100)) return '自动压缩比例必须是 1 到 100 的整数。'
  const match = /^(\d+)([km]?)$/i.exec(compact)
  const scale = match?.[2]?.toLowerCase()
  const window = match ? Number(match[1]) * (scale === 'm' ? 1000000 : scale === 'k' ? 1000 : 1) : 0
  if (compact && (window < 100000 || window > 2147483647)) return '原有固定窗口无效，请切换为比例压缩或跟随客户端。'
  if (runtime.disable1M && (Number(max) > 200000 || window > 200000))
    return '禁止 1M 时，上下文和原有固定窗口都不能超过 200000 Token。'
  if (max && window > Number(max)) return '原有固定窗口超过模型上下文，请切换为比例压缩或跟随客户端。'
  if (models.some(item => /\[1m\]/i.test(item.model))) return '请从模型族标识中移除 [1m]，改用“声明 1M”选项。'
  if (models.some(item => item.supports1M && !item.model)) return '声明 1M 前请填写模型标识，或取消勾选。'
  if (limitsClaude1M(runtime)) {
    if (/\[1m\]/i.test(override)) return '请先移除配置文件中 ANTHROPIC_MODEL 的 [1m] 后缀。'
    if (models.some(item => item.supports1M) || [runtime.model, runtime.subagentModel].some(id => /\[1m\]/i.test(id))) {
      return '当前窗口与 1M 声明冲突，请取消模型族的 1M 勾选并移除默认模型、子代理模型的 [1m] 后缀。'
    }
  }
  return ''
}

export function proxyPreset(runtime: ClaudeCodeRuntime, models: ClaudeCodeModelDefault[]) {
  const stripSuffix = (id: string) => id.replace(/(?:\[1m\]\s*)+$/i, '').trim()
  return {
    runtime: {
      ...runtime,
      model: stripSuffix(runtime.model),
      subagentModel: stripSuffix(runtime.subagentModel),
      maxContextTokens: '200000',
      autoCompactWindow: '',
      autoCompactPercent: DEFAULT_COMPACT_PERCENT,
      disable1M: true,
      disableTraffic: true,
      disableMarketplace: true,
      disableTitle: true,
      disableSuggestions: true
    },
    models: models.map(item => ({ ...item, model: stripSuffix(item.model), supports1M: false }))
  }
}
