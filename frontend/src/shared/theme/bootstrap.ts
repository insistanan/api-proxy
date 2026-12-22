import { DEFAULT_THEME, THEME_OPTIONS } from '@/shared/theme/catalog'
import type { ThemeOpacity, ThemeSettings } from '@/shared/theme/types'

export const THEME_STORAGE_KEY = 'api-proxy-theme'

function isRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value)
}

function hasOption<T extends Record<string, string>>(options: T, value: unknown): boolean {
  return Object.prototype.hasOwnProperty.call(options, String(value))
}

function pickStringOption<K extends Exclude<keyof typeof THEME_OPTIONS, 'opacity'>>(
  settings: Record<string, unknown>,
  key: K
): ThemeSettings[K] {
  const value = settings[key]
  if (typeof value !== 'string' || !hasOption(THEME_OPTIONS[key], value)) {
    throw new Error(`无效的主题选项：${key}`)
  }
  return value as ThemeSettings[K]
}

export function parseTheme(text: string): ThemeSettings {
  const settings: unknown = JSON.parse(text)
  if (!isRecord(settings)) throw new Error('主题配置必须是对象')
  if (settings.schemaVersion !== 1) throw new Error('不支持的主题配置版本')
  const mode = pickStringOption(settings, 'mode')
  const palette = pickStringOption(settings, 'palette')
  const surface = pickStringOption(settings, 'surface')
  const radius = pickStringOption(settings, 'radius')
  const decoration = pickStringOption(settings, 'decoration')
  if (!hasOption(THEME_OPTIONS.opacity, settings.opacity)) throw new Error('无效的主题选项：opacity')
  if (typeof settings.opacity !== 'number') throw new Error('主题透明度必须是数字')
  return {
    schemaVersion: 1,
    mode,
    palette,
    surface,
    radius,
    decoration,
    opacity: settings.opacity as ThemeOpacity
  }
}

export function readTheme(storage: Pick<Storage, 'getItem' | 'setItem'>): ThemeSettings {
  const saved = storage.getItem(THEME_STORAGE_KEY)
  if (saved !== null) return parseTheme(saved)
  const legacy = storage.getItem('api-proxy-preferences')
  if (legacy === null) return { ...DEFAULT_THEME }
  const old: unknown = JSON.parse(legacy)
  if (!old || typeof old !== 'object') throw new Error('旧偏好配置格式无效')
  const legacyRecord = old as Record<string, unknown>
  const preference = legacyRecord.darkModePreference
  if (preference === undefined) return { ...DEFAULT_THEME }
  if (preference !== 'auto' && preference !== 'dark' && preference !== 'light') throw new Error('旧明暗偏好无效')
  const migrated: ThemeSettings = {
    ...DEFAULT_THEME,
    mode: preference === 'auto' ? 'system' : preference
  }
  // 写入新配置成功后才清理旧字段，保留认证以外的其他偏好。
  storage.setItem(THEME_STORAGE_KEY, JSON.stringify(migrated))
  const { darkModePreference: _removed, ...rest } = legacyRecord
  storage.setItem('api-proxy-preferences', JSON.stringify(rest))
  return migrated
}
