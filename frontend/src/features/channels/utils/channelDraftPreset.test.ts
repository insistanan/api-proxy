import { describe, expect, it } from 'vitest'
import { defaultChannelForm } from '@/features/channels/composables/useChannelEditor'
import { applyVisionChannelPreset } from '@/features/channels/utils/channelDraftPreset'

describe('applyVisionChannelPreset', () => {
  it('图片理解池预设开启图片理解并退出常规调度', () => {
    const form = defaultChannelForm('messages')

    applyVisionChannelPreset(form)

    expect(form.visionCapable).toBe(true)
    expect(form.excludeFromConversation).toBe(true)
  })
})
