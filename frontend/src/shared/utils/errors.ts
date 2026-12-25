/** 统一提取错误展示文本：Error 取 message，非 Error 值使用调用方回退或字符串化。 */
export function errorMessage(error: unknown, fallback?: string): string {
  if (error instanceof Error) return error.message
  return fallback ?? String(error)
}
