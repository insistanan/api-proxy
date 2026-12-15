// 设置表单共用的页面类型与操作提示。
export type SettingsSection =
  | 'appearance'
  | 'network'
  | 'gateway'
  | 'ai'
  | 'search'
  | 'official-skills'
  | 'content-safety'
  | 'disguise'
  | 'prompts'
  | 'model-suggestions'
  | 'schedules'
  | 'extensions'
  | 'export'
export type SettingsNotice = { type: 'success' | 'warning' | 'error'; message: string } | null
