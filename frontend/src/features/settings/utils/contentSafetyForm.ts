// 内容安全表单的默认草稿与旧配置规范化；不访问网络或组件状态。
import type { ContentSafetySettings, CustomRuleItem, SensitiveInfoRule } from '@/types'
import { defaultSemanticSafety } from '@/features/extensions/datasets/config'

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
    ipMaskScope: 'all'
  },
  credential: {
    enabled: false,
    userInputMode: 'block',
    toolResultMode: 'block',
    toolArgumentMode: 'block',
    enabledRules: []
  },
  dangerousCmd: {
    semantic: defaultSemanticSafety(),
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
    entries: ['127.0.0.1', 'localhost', '0.0.0.0', '::1']
  },
  customRules: {
    enabled: false,
    rules: []
  }
})

export const normalizeContentSafety = (
  settings: ContentSafetySettings | null | undefined
): ContentSafetySettings => {
  const defaults = defaultContentSafety()
  if (!settings) return defaults

  const sensitiveWord = settings.sensitiveWord
  const sensitiveInfo = settings.sensitiveInfo
  const credential = settings.credential
  const dangerousCmd = settings.dangerousCmd

  const rawInfoRules = Array.isArray(sensitiveInfo?.enabledRules)
    ? (sensitiveInfo.enabledRules as string[])
    : []
  const legacyAPIKey = rawInfoRules.includes('api_key')
  const normalizedInfoRules = rawInfoRules.filter(rule => rule !== 'api_key') as SensitiveInfoRule[]

  return {
    enabled: settings.enabled,
    sensitiveData: {
      mode: settings.sensitiveData?.mode === 'mask' ? 'mask' : 'block'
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
      ipMaskScope:
        sensitiveInfo?.ipMaskScope === 'all' || sensitiveInfo?.ipMaskScope === 'public'
          ? sensitiveInfo.ipMaskScope
          : defaults.sensitiveInfo.ipMaskScope
    },
    credential: {
      ...defaults.credential,
      ...(credential || {}),
      enabled: credential?.enabled ?? (legacyAPIKey && Boolean(sensitiveInfo?.enabled)),
      userInputMode: credential?.userInputMode ?? (legacyAPIKey ? 'mask' : defaults.credential.userInputMode),
      toolResultMode: credential?.toolResultMode ?? defaults.credential.toolResultMode,
      toolArgumentMode: credential?.toolArgumentMode ?? defaults.credential.toolArgumentMode,
      enabledRules: Array.isArray(credential?.enabledRules)
        ? [...credential.enabledRules]
        : legacyAPIKey
          ? ['api_key']
          : []
    },
    dangerousCmd: {
      ...defaults.dangerousCmd,
      ...(dangerousCmd || {}),
      semantic: {
        ...defaultSemanticSafety(),
        ...dangerousCmd?.semantic,
        datasetIds: [...(dangerousCmd?.semantic?.datasetIds ?? [])],
        embedding: { ...defaultSemanticSafety().embedding, ...dangerousCmd?.semantic?.embedding }
      },
      enabledRules: Array.isArray(dangerousCmd?.enabledRules)
        ? [...dangerousCmd.enabledRules]
        : dangerousCmd
          ? []
          : [...defaults.dangerousCmd.enabledRules],
      aiGate: {
        ...defaults.dangerousCmd.aiGate,
        ...(dangerousCmd?.aiGate || {}),
        protocol: dangerousCmd?.aiGate?.protocol === 'systemone' ? 'decisions' : dangerousCmd?.aiGate?.protocol ?? 'chat',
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
      entries: Array.isArray(settings.allowlist?.entries)
        ? settings.allowlist.entries.filter(entry => typeof entry === 'string' && entry !== '')
        : [...defaults.allowlist.entries]
    },
    customRules: {
      ...defaults.customRules,
      ...(settings.customRules || {}),
      rules: Array.isArray(settings.customRules?.rules)
        ? settings.customRules.rules
            .filter(
              (rule): rule is CustomRuleItem =>
                rule && typeof rule.name === 'string' && typeof rule.type === 'string' && typeof rule.pattern === 'string'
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
    if (!/^[A-Z0-9_]{1,16}$/.test(rule.type)) return `自定义规则 ${rule.name} 的类型前缀只能包含大写字母、数字和下划线（1-16 位）`
    if (seenTypes.has(rule.type)) return `自定义规则类型前缀 ${rule.type} 重复`
    seenTypes.add(rule.type)
    if (!rule.pattern.trim()) return `自定义规则 ${rule.name} 缺少正则表达式`
  }
  return null
}

export function validateContentSafetyForSave(settings: ContentSafetySettings): string | null {
  if (!settings.enabled) return null
  const { sensitiveInfo, credential, dangerousCmd, customRules, sensitiveData } = settings
  const gate = dangerousCmd.aiGate

  for (const [group, label] of [
    [sensitiveInfo, '个人信息保护'],
    [credential, '凭据保护'],
    [dangerousCmd, '危险命令检测']
  ] as const) {
    if (group.enabled && group.enabledRules.length === 0) return `${label}已启用，但未选择任何规则`
  }
  if (gate.enabled && !dangerousCmd.enabled) return '危险命令 AI 闸门依赖危险命令检测：请先启用危险命令检测'
  if (customRules.enabled && sensitiveData.mode !== 'mask') return '自定义检测规则依赖可逆脱敏：请将敏感数据处置切换为可逆脱敏'
  if (customRules.enabled && customRules.rules.length === 0) return '自定义检测规则已启用，但没有配置任何规则'

  const customRuleError = validateCustomRulesForSave(customRules.rules)
  if (customRuleError) return customRuleError
  if (gate.enabled && (gate.waitSeconds < 3 || gate.waitSeconds > 120 || !Number.isInteger(gate.waitSeconds))) {
    return '危险命令 AI 闸门等待秒数必须是 3 到 120 之间的整数'
  }
  return null
}
