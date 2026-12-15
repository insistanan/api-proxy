// 快速添加从粘贴文本中提取连接地址、密钥和渠道名称。
const MAX_BASE_URLS = 10

const looksLikeConfigKey = (token: string): boolean => /^[A-Z][A-Z0-9]*(_[A-Z][A-Z0-9]*)+$/.test(token)

// 先识别已知密钥格式，再用通用规则判断代理和自定义密钥。
const PLATFORM_KEY_PATTERNS: RegExp[] = [
  // OpenAI Project Key (新格式，最长，优先匹配)
  /^sk-proj-[a-zA-Z0-9_-]{50,}$/,
  // Anthropic Claude
  /^sk-ant-api03-[a-zA-Z0-9_-]{50,}$/,
  // OpenRouter (混合大小写字母数字)
  /^sk-or-v1-[a-zA-Z0-9]{50,}$/,
  // OpenAI Legacy / DeepSeek / Moonshot / 01.AI / SiliconFlow
  /^sk-[a-zA-Z0-9]{20,}$/,
  // Google Gemini/PaLM (通常 39 字符，允许一定范围)
  /^AIza[0-9A-Za-z_-]{30,}$/,
  // Hugging Face
  /^hf_[a-zA-Z0-9]{30,}$/,
  // Groq
  /^gsk_[a-zA-Z0-9]{40,}$/,
  // Perplexity
  /^pplx-[a-zA-Z0-9]{40,}$/,
  // Replicate
  /^r8_[a-zA-Z0-9]{20,}$/,
  // 智谱 AI (id.secret 格式)
  /^[a-zA-Z0-9]{20,}\.[a-zA-Z0-9]{10,}$/,
  // 火山引擎 Ark (UUID 格式)
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
  // 火山引擎 IAM AK
  /^AK[A-Z]{2,4}[a-zA-Z0-9]{20,}$/
]

// 顺序决定同一路径命中多个端点时用哪个端点推断协议。
const UPSTREAM_ENDPOINTS = [
  ['/messages', 'claude'],
  ['/chat/completions', 'openai'],
  ['/responses', 'responses'],
  ['/images/generations', 'openai'],
  ['/images/edits', 'openai'],
  ['/images/variations', 'openai'],
  ['/generatecontent', 'gemini']
] as const

type DetectedServiceType = (typeof UPSTREAM_ENDPOINTS)[number][1] | null

export const isValidApiKey = (token: string): boolean => {
  if (looksLikeConfigKey(token)) return false
  if (PLATFORM_KEY_PATTERNS.some(pattern => pattern.test(token))) return true

  // 通用前缀的后缀需要有随机特征，避免把普通单词当成密钥。
  if (/^[a-zA-Z]{2,6}[-_][a-zA-Z0-9_-]{10,}$/.test(token)) {
    const suffix = token.replace(/^[a-zA-Z]{2,6}[-_]/, '')
    const hasDigit = /\d/.test(suffix)
    const hasMixedCase = /[a-z]/.test(suffix) && /[A-Z]/.test(suffix)
    if (hasDigit || hasMixedCase) {
      return true
    }
  }

  // 保留对 JWT 和没有前缀的长密钥的识别。
  if (/^eyJ[a-zA-Z0-9_-]+\.[a-zA-Z0-9_-]+\./.test(token) && token.length >= 20) {
    return true
  }

  if (token.length >= 32 && /^[a-zA-Z0-9_-]+$/.test(token) && /[a-zA-Z]/.test(token) && /\d/.test(token)) {
    return true
  }

  return /^(sk|api|key|ut|hf|gsk|cr|ms|r8|pplx)[-_].+$/i.test(token)
}

/**
 * 检测字符串是否为有效的 URL
 *
 * 要求：
 * - 必须以 http:// 或 https:// 开头
 * - 必须包含有效域名（域名段不能以横线开头或结尾）
 * - 支持末尾 # 标记（用于跳过自动添加 /v1）
 */
export const isValidUrl = (token: string): boolean => {
  // 域名段不能以横线开头或结尾，支持末尾 # 或 / 或直接结束
  return /^https?:\/\/[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*(:\d+)?(\/|#|$)/i.test(
    token
  )
}

/**
 * 从输入中提取所有 token
 * 按空白/逗号/分号/中文冒号/换行/引号（中英文）/等号/%20 分割
 */
const extractTokens = (input: string): string[] => {
  return input
    .replace(/%20/g, ' ')
    .split(/[\n\s,;，；：="\u201c\u201d'\u2018\u2019]+/)
    .filter(t => t.length > 0)
}

const extractChannelName = (input: string): string => {
  const lines = input
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(Boolean)

  for (const line of lines) {
    const match = line.match(/^(?:name|channel|名称|渠道|渠道名称)\s*[:：=]\s*(.+)$/i)
    if (match?.[1]) {
      // 清理旧版本复制后累积的名称前缀，避免再次复制时继续叠加。
      return match[1]
        .trim()
        .replace(/^["'“”‘’]+|["'“”‘’]+$/g, '')
        .replace(/^(?:名称\s*[:：]\s*)+/, '')
    }
  }

  for (const line of lines) {
    const tokens = extractTokens(line)
    const hasConfigValue = tokens.some(token => isValidUrl(token) || isValidApiKey(token) || looksLikeConfigKey(token))
    if (!hasConfigValue && line.length >= 2 && line.length <= 40) {
      return line.replace(/^["'“”‘’]+|["'“”‘’]+$/g, '')
    }
  }

  return ''
}

// 去除匹配的端点路径，保留版本前缀和用户添加的 # 标记。
const detectServiceTypeAndCleanUrl = (url: string): { serviceType: DetectedServiceType; cleanedUrl: string } => {
  const unchanged = { serviceType: null, cleanedUrl: url }
  let parsed: URL
  try {
    parsed = new URL(url.replace(/#$/, ''))
  } catch {
    return unchanged
  }

  const path = parsed.pathname.toLowerCase()
  for (const [endpoint, serviceType] of UPSTREAM_ENDPOINTS) {
    const index = path.indexOf(endpoint)
    if (index < 0) continue
    parsed.pathname = path.slice(0, index) || '/'
    const suffix = url.endsWith('#') ? '#' : ''
    return { serviceType, cleanedUrl: parsed.toString().replace(/\/$/, '') + suffix }
  }
  return unchanged
}

export const parseQuickInput = (
  input: string,
  options: { useFullUrl?: boolean } = {}
): {
  detectedBaseUrl: string
  detectedBaseUrls: string[]
  detectedApiKeys: string[]
  detectedChannelName: string
  detectedServiceType: DetectedServiceType
} => {
  const detectedBaseUrls: string[] = []
  const detectedApiKeys: string[] = []
  const detectedChannelName = extractChannelName(input)
  const useFullUrl = options.useFullUrl
  let detectedServiceType: DetectedServiceType = null

  // 完整地址中的等号和 %20 属于 URL 内容，不能按普通配置分隔符拆开。
  const tokens = useFullUrl
    ? input.match(/https?:\/\/[^\s"'“”‘’，,；;]+|[^\s,;，；：="“”'‘’]+/g) || []
    : extractTokens(input)

  for (const token of tokens) {
    if (!isValidUrl(token)) {
      if (isValidApiKey(token) && !detectedApiKeys.includes(token)) detectedApiKeys.push(token)
      continue
    }
    if (detectedBaseUrls.length >= MAX_BASE_URLS) continue

    const url = useFullUrl ? token : token.replace(/\/(#?)$/, '$1')
    const detected = detectServiceTypeAndCleanUrl(url)
    const baseUrl = useFullUrl ? url : detected.cleanedUrl
    if (detectedBaseUrls.includes(baseUrl)) continue

    detectedBaseUrls.push(baseUrl)
    detectedServiceType ??= detected.serviceType
  }

  return {
    detectedBaseUrl: detectedBaseUrls[0] || '',
    detectedBaseUrls,
    detectedApiKeys,
    detectedChannelName,
    detectedServiceType
  }
}
