export const newDraftId = () => `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`

export function draftJSON(value: unknown): string {
  if (!value || typeof value !== 'object' || !Object.keys(value).length) return ''
  return JSON.stringify(value, null, 2)
}
