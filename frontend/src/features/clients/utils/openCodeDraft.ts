import type { OpenCodeConfig, OpenCodeModel, OpenCodeProvider, OpenCodeVariant, SaveOpenCodeProvider } from '@/types'
import type { OpenCodeImportModel } from '@/features/clients/utils/proxyModelImport'
import { optionalModelLimit } from '@/features/clients/utils/modelLimit'
import { parseJSONObject } from '@/shared/utils/parseJSONObject'
import { newDraftId, draftJSON } from '@/features/clients/utils/providerDraft'

interface EditableVariant extends OpenCodeVariant {
  name: string
  enabled: boolean
}

export interface EditableModel extends Omit<OpenCodeModel, 'options' | 'variants'> {
  localId: string
  variantsEnabled: boolean
  variants: EditableVariant[]
  supportsImage: boolean
  optionsText: string
}

export interface EditableProvider extends Omit<OpenCodeProvider, 'headers' | 'options' | 'models'> {
  apiKey: string
  apiKeyAction: SaveOpenCodeProvider['apiKeyAction']
  headersText: string
  optionsText: string
  models: EditableModel[]
}

export const reasoningEfforts = [
  { title: '不启用推理', value: 'none' },
  { title: '低', value: 'low' },
  { title: '中', value: 'medium' },
  { title: '高', value: 'high' },
  { title: '超高', value: 'xhigh' },
  { title: '最高', value: 'max' }
]

// 思考等级从低到高的标准排序，用于加载后端配置时保证 variants 显示顺序一致
const reasoningEffortOrder = reasoningEfforts.map(effort => effort.value)

// 从后端 options 推断识图开关状态（attachment 为 false 或 modalities.input 不含 image 视为关闭；
// V2 的 capabilities 已由后端映射为同样的字段）
const detectSupportsImage = (options: Record<string, unknown>): boolean => {
  if (options.attachment === false) return false
  const modalities = options.modalities as { input?: string[] } | undefined
  if (modalities?.input && Array.isArray(modalities.input)) {
    return modalities.input.includes('image')
  }
  // 后端 applyOpenCodeImageDefaults 默认给 true + [text,image]，未显式关闭时视为开
  return true
}

export const toEditableProvider = (provider: OpenCodeProvider): EditableProvider => ({
  ...provider,
  apiKey: '',
  apiKeyAction: 'keep',
  headersText: draftJSON(provider.headers),
  optionsText: draftJSON(provider.options),
  models: provider.models.map(model => {
    const options = { ...model.options }
    delete options.reasoningEffort
    const supportsImage = detectSupportsImage(options)
    // 识图字段从 options 中剥离，由专门开关管理
    delete options.attachment
    delete options.modalities
    const rawVariants = model.variants ?? {}
    const variantNames = Object.keys(rawVariants).sort((a, b) => {
      const indexA = reasoningEffortOrder.indexOf(a)
      const indexB = reasoningEffortOrder.indexOf(b)
      // 自定义等级排在已知等级之后，再按名称排序。
      if (indexA === -1 && indexB === -1) return a.localeCompare(b)
      if (indexA === -1) return 1
      if (indexB === -1) return -1
      return indexA - indexB
    })
    // 默认思考等级由后端单独映射：V2 取 models.<id>.settings.reasoningEffort，V1 取 options.reasoningEffort。
    const variantsEnabled = variantNames.length > 0
    const variants = variantNames.length
      ? variantNames.map(name => ({
          name,
          reasoningEffort: rawVariants[name]?.reasoningEffort ?? 'high',
          enabled: true
        }))
      : reasoningEffortOrder.map(name => ({
          name,
          reasoningEffort: name,
          enabled: !model.defaultReasoningEffort || name === model.defaultReasoningEffort
        }))
    return {
      ...model,
      thinkingSignature: model.thinkingSignature ?? ('inherit' as const),
      localId: newDraftId(),
      variantsEnabled,
      variants,
      supportsImage,
      optionsText: draftJSON(options)
    }
  })
})

export const newModelDraft = (model: OpenCodeImportModel, variantsEnabled: boolean): EditableModel => ({
  ...model,
  localId: newDraftId(),
  defaultReasoningEffort: '',
  thinkingSignature: 'inherit',
  variantsEnabled,
  variants: Object.entries(model.variants).map(([name, variant]) => ({
    name,
    reasoningEffort: variant.reasoningEffort,
    enabled: true
  })),
  optionsText: ''
})

export const prepareProvider = (
  provider: EditableProvider,
  writeFormat: OpenCodeConfig['writeFormat']
): SaveOpenCodeProvider => {
  const headers = parseJSONObject(provider.headersText, `提供商 ${provider.id} 的请求头`)
  if (Object.values(headers).some(value => typeof value !== 'string'))
    throw new Error(`提供商 ${provider.id} 的请求头值必须是字符串`)
  return {
    id: provider.id.trim(),
    name: provider.name.trim(),
    protocol: provider.protocol,
    npm: provider.npm.trim(),
    baseUrl: provider.baseUrl.trim(),
    apiKeyAction: provider.apiKeyAction,
    apiKey: provider.apiKey,
    headers: headers as Record<string, string>,
    options: parseJSONObject(provider.optionsText, `提供商 ${provider.id} 的高级选项`),
    models: provider.models.map(model => {
      const options = parseJSONObject(model.optionsText, `模型 ${model.key || '新模型'} 的高级选项`)
      // 识图开关写回 options（与后端 applyOpenCodeImageDefaults 字段对齐）
      if (model.supportsImage) {
        options.attachment = true
        options.modalities = { input: ['text', 'image'], output: ['text'] }
      } else {
        options.attachment = false
      }
      // variants
      const variants: Record<string, OpenCodeVariant> = {}
      if (model.variantsEnabled) {
        const enabledVariants = model.variants.filter(v => v.enabled && v.name.trim())
        if (enabledVariants.length === 0)
          throw new Error(`模型 ${model.key || '新模型'} 开启了 Variants 但未启用任何变体`)
        for (const v of enabledVariants) {
          variants[v.name.trim()] = { reasoningEffort: v.reasoningEffort }
        }
      }
      return {
        key: model.key.trim(),
        apiModelId: model.apiModelId.trim(),
        name: model.name.trim(),
        contextLimit: optionalModelLimit(model.contextLimit, '模型 ' + model.key + ' 的上下文窗口') ?? 0,
        inputLimit: optionalModelLimit(model.inputLimit, '模型 ' + model.key + ' 的最大输入') ?? 0,
        outputLimit: optionalModelLimit(model.outputLimit, '模型 ' + model.key + ' 的最大输出') ?? 0,
        defaultReasoningEffort: model.defaultReasoningEffort,
        thinkingSignature:
          writeFormat === 'v2' && provider.protocol === 'messages' ? model.thinkingSignature : undefined,
        options,
        variants: model.variantsEnabled ? variants : {}
      }
    })
  }
}
