import type { ThemePalette, ThemePreset, ThemeSettings } from '@/shared/theme/types'

export const DEFAULT_THEME: ThemeSettings = {
  schemaVersion: 1,
  mode: 'system',
  palette: 'ink',
  surface: 'soft',
  radius: 'standard',
  decoration: 'none',
  opacity: 100
}
export const THEME_OPTIONS = {
  mode: { light: '亮色', dark: '暗色', system: '跟随系统' },
  palette: {
    ink: '砚墨',
    ocean: '海蓝',
    forest: '森林',
    sunset: '暖橙',
    rose: '玫瑰',
    pop: '跃色撞色',
    breeze: '清岚青蓝',
    sultan: '苏丹暗金'
  },
  surface: { flat: '扁平', soft: '柔和', raised: '厚重', glass: '玻璃', bold: '描边撞色', antique: '鎏金文书' },
  radius: { square: '方角', standard: '标准', rounded: '圆润' },
  decoration: {
    none: '主题底纹',
    plain: '纯色',
    waves: '波浪',
    glow: '光晕',
    confetti: '几何彩点',
    arabesque: '八角星暗纹'
  },
  opacity: { 60: '60%', 70: '70%', 85: '85%', 92: '92%', 100: '100%' }
} as const

export const PALETTE_SWATCHES: Record<ThemePalette, { primary: string; accent: string }> = {
  ink: { primary: '#3e4da8', accent: '#a55e3c' },
  ocean: { primary: '#126591', accent: '#388ba3' },
  forest: { primary: '#236e4e', accent: '#52b7a5' },
  sunset: { primary: '#b83f2a', accent: '#c1804a' },
  rose: { primary: '#9a2c70', accent: '#c46a92' },
  pop: { primary: '#a51c82', accent: '#abc428' },
  breeze: { primary: '#1d6977', accent: '#8fc5cf' },
  sultan: { primary: '#762c32', accent: '#b48f56' }
}

export const THEME_PRESETS: ThemePreset[] = [
  {
    id: 'pop',
    name: '跃色',
    description: '莓紫 × 青柠，描边与几何彩点',
    settings: { palette: 'pop', surface: 'bold', radius: 'rounded', decoration: 'confetti', opacity: 100 }
  },
  {
    id: 'breeze',
    name: '清岚',
    description: '雾白 × 青蓝，轻盈而有序',
    settings: { palette: 'breeze', surface: 'soft', radius: 'standard', decoration: 'none', opacity: 100 }
  },
  {
    id: 'ink',
    name: '砚墨',
    description: '靛蓝 × 素纸，克制耐看默认风格',
    settings: { palette: 'ink', surface: 'soft', radius: 'standard', decoration: 'none', opacity: 100 }
  },
  {
    id: 'ocean',
    name: '海浪',
    description: '深海蓝 × 扁平层，清透波浪底纹',
    settings: { palette: 'ocean', surface: 'flat', radius: 'standard', decoration: 'waves', opacity: 100 }
  },
  {
    id: 'forest',
    name: '森林',
    description: '苍松绿 × 柔和圆角，自然沉静',
    settings: { palette: 'forest', surface: 'soft', radius: 'rounded', decoration: 'none', opacity: 100 }
  },
  {
    id: 'sunset',
    name: '落日',
    description: '赤陶橙 × 立体厚卡，暖调微澜',
    settings: { palette: 'sunset', surface: 'raised', radius: 'rounded', decoration: 'waves', opacity: 100 }
  },
  {
    id: 'glass',
    name: '流光玻璃',
    description: '透光毛玻璃 × 流光渐变，层次通透',
    settings: { palette: 'ink', surface: 'glass', radius: 'rounded', decoration: 'glow', opacity: 70 }
  },
  {
    id: 'studio',
    name: '方正工作台',
    description: '紫玫 × 利落方角，高密工程质感',
    settings: { palette: 'rose', surface: 'raised', radius: 'square', decoration: 'none', opacity: 100 }
  },
  {
    id: 'sultan',
    name: '苏丹秘卷',
    description: '青墨桌面、酒红卡槽与黄铜压边的旧纸文书',
    settings: { palette: 'sultan', surface: 'antique', radius: 'square', decoration: 'arabesque', opacity: 100 }
  }
]
