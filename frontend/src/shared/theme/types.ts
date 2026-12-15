export type ThemeMode = 'light' | 'dark' | 'system'
export type ThemePalette = 'ink' | 'ocean' | 'forest' | 'sunset' | 'rose' | 'pop' | 'breeze' | 'sultan'
export type ThemeSurface = 'flat' | 'soft' | 'raised' | 'glass' | 'bold' | 'antique'
export type ThemeRadius = 'square' | 'standard' | 'rounded'
export type ThemeDecoration = 'none' | 'plain' | 'waves' | 'glow' | 'confetti' | 'arabesque'
export type ThemeOpacity = 60 | 70 | 85 | 92 | 100

export interface ThemeSettings {
  schemaVersion: 1
  mode: ThemeMode
  palette: ThemePalette
  surface: ThemeSurface
  radius: ThemeRadius
  decoration: ThemeDecoration
  opacity: ThemeOpacity
}

export type ThemePreset = {
  id: string
  name: string
  description?: string
  settings: Omit<ThemeSettings, 'schemaVersion' | 'mode'>
}
