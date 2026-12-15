import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'

export type ChannelDraftPreset = 'vision'

export function applyVisionChannelPreset(
  form: Pick<ChannelFormState, 'visionCapable' | 'excludeFromConversation'>
): void {
  form.visionCapable = true
  form.excludeFromConversation = true
}
