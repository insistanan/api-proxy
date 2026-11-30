// 空值和 0 表示不指定容量；无效输入必须在提交前报错，不能被当成空值。
export function optionalModelLimit(value: unknown, label: string): number | undefined {
  if (value == null || (typeof value === 'string' && !value.trim())) return undefined
  if (typeof value !== 'number' && typeof value !== 'string') {
    throw new Error(label + '必须是非负整数')
  }
  const limit = Number(value)
  if (!Number.isSafeInteger(limit) || limit < 0) throw new Error(label + '必须是非负整数')
  return limit === 0 ? undefined : limit
}
