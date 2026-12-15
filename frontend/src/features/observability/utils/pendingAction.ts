import type { GatePending } from '@/types/security'

export function isPendingActionAvailable(
  item: Pick<GatePending, 'expiresAt' | 'id'>,
  now: number,
  verifyingId: number | null
) {
  return item.id !== verifyingId && Date.parse(item.expiresAt) > now
}
