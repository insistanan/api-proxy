import { formatNumber } from '@/shared/utils/format'
import type { CodexCatalogModel, CodexRuntimeSettings } from '@/types'

export const PERSISTENT_EFFORT = 'persistent'

export const DEFAULT_CODEX_RUNTIME_SETTINGS: CodexRuntimeSettings = {
  daemonAutoStart: true,
  statsigGates: true,
  analyticsEnabled: true,
  feedbackEnabled: true,
  otelEnabled: true,
  updateCheckEnabled: true
}

export const DISABLED_CODEX_RUNTIME_SETTINGS: CodexRuntimeSettings = {
  daemonAutoStart: false,
  statsigGates: false,
  analyticsEnabled: false,
  feedbackEnabled: false,
  otelEnabled: false,
  updateCheckEnabled: false
}

export interface CodexDefaultSelection {
  model: string
  effort: string
  fastMode: boolean
  persistentMode: boolean
}

// 合并 models.json 条目与动态获取的内置模型：
// models.json 中已存在的条目优先（保留定制内容与状态），尚未落盘的内置模型按 slug 补齐，
// 使未创建 models.json 时也能在列表中查看和编辑 Codex 内置模型。
export const mergeCodexDisplayModels = (
  catalogModels?: CodexCatalogModel[],
  builtinModels?: CodexCatalogModel[]
): CodexCatalogModel[] => {
  const bySlug = new Map<string, CodexCatalogModel>()
  for (const model of catalogModels ?? []) {
    bySlug.set(model.slug, model)
  }
  for (const model of builtinModels ?? []) {
    if (!bySlug.has(model.slug)) {
      bySlug.set(model.slug, model)
    }
  }
  return [...bySlug.values()].sort((a, b) => a.slug.localeCompare(b.slug))
}

export const formatContextWindow = (value: number) => {
  if (value >= 1048576 && value % 1048576 === 0) return `${value / 1048576}M`
  if (value >= 1000000 && value % 1000000 === 0) return `${value / 1000000}M`
  if (value >= 1000 && value % 1000 === 0) return `${value / 1000}K`
  return formatNumber(value)
}
