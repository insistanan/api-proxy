// 内容安全表单的默认草稿与旧配置规范化；不访问网络或组件状态。
import type { ContentSafetySettings, CustomRuleItem, SensitiveInfoRule } from '@/types'

export const defaultContentSafety = (): ContentSafetySettings => ({
  enabled: false,
  sensitiveData: {
    mode: 'block'
  },
  sensitiveWord: {
    enabled: false,
    pornographyEnabled: false,
    gamblingEnabled: false,
    drugsEnabled: false,
    violenceTerrorEnabled: false,
    politicalEnabled: false,
    illegalCrimeEnabled: false,
    customWords: []
  },
  sensitiveInfo: {
    enabled: false,
    mode: 'mask',
    enabledRules: [],
    ipMaskScope: 'public'
  },
  credential: {
    enabled: false,
    enabledRules: []
  },
  dangerousCmd: {
    enabled: false,
    enabledRules: [],
    aiGate: {
      enabled: false,
      protocol: 'chat',
      model: '',
      channelId: '',
      waitSeconds: 10
    }
  },
  whitelist: {
    enabled: false,
    toolNames: []
  },
  allowlist: {
    enabled: true,
    entries: ['127.0.0.1', 'localhost', '0.0.0.0', '::1'],
    patterns: []
  },
  customRules: {
    enabled: false,
    rules: []
  }
})

export const normalizeContentSafety = (settings: ContentSafetySettings | null | undefined): ContentSafetySettings => {
  const defaults = defaultContentSafety()
  if (!settings) return defaults

  const sensitiveWord = settings.sensitiveWord
  const sensitiveInfo = settings.sensitiveInfo
  const credential = settings.credential
  const dangerousCmd = settings.dangerousCmd

  const rawInfoRules = Array.isArray(sensitiveInfo?.enabledRules) ? (sensitiveInfo.enabledRules as string[]) : []
  const legacyAPIKey = rawInfoRules.includes('api_key')
  const normalizedInfoRules = rawInfoRules.filter(rule => rule !== 'api_key') as SensitiveInfoRule[]

  return {
    enabled: settings.enabled,
    sensitiveData: {
      mode: legacyAPIKey ? 'mask' : (settings.sensitiveData?.mode ?? defaults.sensitiveData.mode)
    },
    sensitiveWord: {
      ...defaults.sensitiveWord,
      ...(sensitiveWord || {}),
      customWords: Array.isArray(sensitiveWord?.customWords) ? [...sensitiveWord.customWords] : []
    },
    sensitiveInfo: {
      ...defaults.sensitiveInfo,
      ...(sensitiveInfo || {}),
      enabled: legacyAPIKey && normalizedInfoRules.length === 0 ? false : Boolean(sensitiveInfo?.enabled),
      enabledRules: normalizedInfoRules,
      ipMaskScope: sensitiveInfo?.ipMaskScope ?? defaults.sensitiveInfo.ipMaskScope
    },
    credential: {
      ...defaults.credential,
      ...(credential || {}),
      enabled: credential?.enabled ?? (legacyAPIKey && Boolean(sensitiveInfo?.enabled)),
      enabledRules: Array.isArray(credential?.enabledRules)
        ? [...credential.enabledRules]
        : legacyAPIKey
          ? ['api_key']
          : []
    },
    dangerousCmd: {
      ...defaults.dangerousCmd,
      ...(dangerousCmd || {}),
      enabledRules: Array.isArray(dangerousCmd?.enabledRules)
        ? [...dangerousCmd.enabledRules]
        : dangerousCmd
          ? []
          : [...defaults.dangerousCmd.enabledRules],
      aiGate: {
        ...defaults.dangerousCmd.aiGate,
        ...(dangerousCmd?.aiGate || {}),
        protocol:
          dangerousCmd?.aiGate?.protocol === 'systemone' ? 'decisions' : (dangerousCmd?.aiGate?.protocol ?? 'chat'),
        model: typeof dangerousCmd?.aiGate?.model === 'string' ? dangerousCmd.aiGate.model : '',
        channelId: typeof dangerousCmd?.aiGate?.channelId === 'string' ? dangerousCmd.aiGate.channelId : '',
        waitSeconds:
          typeof dangerousCmd?.aiGate?.waitSeconds === 'number' && dangerousCmd.aiGate.waitSeconds > 0
            ? dangerousCmd.aiGate.waitSeconds
            : defaults.dangerousCmd.aiGate.waitSeconds
      }
    },
    whitelist: {
      ...defaults.whitelist,
      ...(settings.whitelist || {}),
      toolNames: Array.isArray(settings.whitelist?.toolNames) ? [...settings.whitelist.toolNames] : []
    },
    allowlist: {
      ...defaults.allowlist,
      ...(settings.allowlist || {}),
      enabled: settings.allowlist?.enabled ?? defaults.allowlist.enabled,
      entries: settings.allowlist
        ? (settings.allowlist.entries ?? []).filter(entry => typeof entry === 'string' && entry !== '')
        : [...defaults.allowlist.entries],
      patterns: Array.isArray(settings.allowlist?.patterns)
        ? settings.allowlist.patterns.filter(pattern => typeof pattern === 'string' && pattern !== '')
        : []
    },
    customRules: {
      ...defaults.customRules,
      ...(settings.customRules || {}),
      rules: Array.isArray(settings.customRules?.rules)
        ? settings.customRules.rules
            .filter(
              (rule): rule is CustomRuleItem =>
                rule &&
                typeof rule.name === 'string' &&
                typeof rule.type === 'string' &&
                typeof rule.pattern === 'string'
            )
            .map(rule => ({ name: rule.name, type: rule.type, pattern: rule.pattern }))
        : []
    }
  }
}

const validateCustomRulesForSave = (rules: CustomRuleItem[]): string | null => {
  const seenNames = new Set<string>()
  const seenTypes = new Set<string>()
  for (const rule of rules) {
    if (!rule.name.trim()) return '自定义规则名不能为空'
    if (rule.name.length > 64) return `自定义规则名 ${rule.name} 超过 64 个字符`
    if (seenNames.has(rule.name)) return `自定义规则名 ${rule.name} 重复`
    seenNames.add(rule.name)
    if (!/^[A-Z0-9_]{1,16}$/.test(rule.type))
      return `自定义规则 ${rule.name} 的类型前缀只能包含大写字母、数字和下划线（1-16 位）`
    if (seenTypes.has(rule.type)) return `自定义规则类型前缀 ${rule.type} 重复`
    seenTypes.add(rule.type)
    if (!rule.pattern.trim()) return `自定义规则 ${rule.name} 缺少正则表达式`
  }
  return null
}

const ALLOWLIST_MAX_ENTRY_RUNES = 256
const ALLOWLIST_MAX_TOTAL_ITEMS = 1000

/** 与后端 ValidateAllowlistItem 保持一致的单条放行规则校验。 */
export function validateAllowlistItem(entry: string, mode: 'exact' | 'wildcard'): string | null {
  if (!entry.trim()) return '放行条目不能为空或纯空白'
  if (Array.from(entry).length > ALLOWLIST_MAX_ENTRY_RUNES) {
    return `单条放行条目不能超过 ${ALLOWLIST_MAX_ENTRY_RUNES} 个字符`
  }
  if (mode === 'wildcard') {
    if (!entry.includes('*')) return '通配模式必须包含 * 通配符'
    if (entry.replace(/\*/g, '') === '') return "通配模式不能仅包含通配符 '*'"
  }
  return null
}

/** 整表校验：单条入口与整表保存共用同一套规则，报错按条目位置定位且不回显重复值。 */
export function validateAllowlistForSave(allowlist: ContentSafetySettings['allowlist']): string | null {
  if (!allowlist.enabled) return null
  const entries = allowlist.entries ?? []
  const patterns = allowlist.patterns ?? []
  const total = entries.length + patterns.length
  if (total > ALLOWLIST_MAX_TOTAL_ITEMS) {
    return `放行列表最多 ${ALLOWLIST_MAX_TOTAL_ITEMS} 条（精确值与通配模式合计），当前 ${total} 条`
  }
  const seenEntries = new Set<string>()
  for (let i = 0; i < entries.length; i++) {
    const error = validateAllowlistItem(entries[i], 'exact')
    if (error) return `第 ${i + 1} 条精确放行值无效：${error}`
    if (seenEntries.has(entries[i])) return `第 ${i + 1} 条精确放行值与先前条目重复`
    seenEntries.add(entries[i])
  }
  const seenPatterns = new Set<string>()
  for (let i = 0; i < patterns.length; i++) {
    const error = validateAllowlistItem(patterns[i], 'wildcard')
    if (error) return `第 ${i + 1} 条通配模式无效：${error}`
    if (seenPatterns.has(patterns[i])) return `第 ${i + 1} 条通配模式与先前条目重复`
    seenPatterns.add(patterns[i])
  }
  return null
}

export const hasValidIPMaskScope = (value: string) => value === 'public' || value === 'all'

export function validateContentSafetyForSave(settings: ContentSafetySettings): string | null {
  if (!settings.enabled) return null
  const { sensitiveInfo, credential, dangerousCmd, customRules, sensitiveData } = settings
  const gate = dangerousCmd.aiGate
  if (sensitiveData.mode !== 'mask' && sensitiveData.mode !== 'block') return '请重新选择敏感数据处置模式'
  if (!hasValidIPMaskScope(sensitiveInfo.ipMaskScope)) return '请重新选择 IP 掩码范围'

  for (const [group, label] of [
    [sensitiveInfo, '个人信息保护'],
    [credential, '凭据保护'],
    [dangerousCmd, '危险命令检测']
  ] as const) {
    if (group.enabled && group.enabledRules.length === 0) return `${label}已启用，但未选择任何规则`
  }
  if (gate.enabled && !dangerousCmd.enabled) return '危险命令 AI 闸门依赖危险命令检测：请先启用危险命令检测'
  if (customRules.enabled && sensitiveData.mode !== 'mask')
    return '自定义检测规则依赖可逆脱敏：请将敏感数据处置切换为可逆脱敏'
  if (customRules.enabled && customRules.rules.length === 0) return '自定义检测规则已启用，但没有配置任何规则'

  const customRuleError = validateCustomRulesForSave(customRules.rules)
  if (customRuleError) return customRuleError
  const allowlistError = validateAllowlistForSave(settings.allowlist)
  if (allowlistError) return allowlistError
  if (gate.enabled && (gate.waitSeconds < 3 || gate.waitSeconds > 120 || !Number.isInteger(gate.waitSeconds))) {
    return '危险命令 AI 闸门等待秒数必须是 3 到 120 之间的整数'
  }
  return null
}
