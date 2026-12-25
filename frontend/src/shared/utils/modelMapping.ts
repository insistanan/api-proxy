// 模型映射的展示选择：把 source → targets[] 摊平，并按入口协议挑出最有代表性的一条规则。
type ModelMappingEntry = readonly [source: string, target: string]

export function normalizeModelMappingEntries(mapping?: Record<string, string[]>): ModelMappingEntry[] {
  return Object.entries(mapping || {}).flatMap(([source, targets]) => {
    const cleanSource = source.trim()
    const targetList = Array.isArray(targets) ? targets : [targets]
    return targetList
      .map(target => [cleanSource, String(target || '').trim()] as const)
      .filter(([mappedSource, target]) => mappedSource && target)
  })
}

/** 按入口协议与服务类型猜用户最关心的模型族；都未命中时取字典序第一条，保证同输入选中同一条。 */
export function preferredMappingEntry(
  entries: ModelMappingEntry[],
  channelType: string,
  serviceType: string
): ModelMappingEntry | undefined {
  const lowerService = (serviceType || '').toLowerCase()
  const preferredTerms =
    channelType === 'messages' || lowerService === 'claude'
      ? ['opus', 'sonnet', 'claude']
      : channelType === 'responses' ||
          channelType === 'images' ||
          lowerService === 'responses' ||
          lowerService === 'openai' ||
          lowerService === 'chat'
        ? ['gpt', 'codex']
        : ['gemini']
  for (const term of preferredTerms) {
    const match = entries.find(([source]) => source.toLowerCase().includes(term))
    if (match) return match
  }
  return [...entries].sort((left, right) => left[0].localeCompare(right[0]))[0]
}
