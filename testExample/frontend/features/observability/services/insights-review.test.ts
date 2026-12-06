import { describe, expect, it } from 'vitest'
import { encodeSessionKey } from '@/features/observability/services/insights-review'

describe('素材会话路径', () => {
  it('中文、冒号和斜线用可逆的 UTF-8 base64url 编码', () => {
    const key = 'responses:主人/会话:one'
    const encoded = encodeSessionKey(key)
    expect(encoded).toMatch(/^[a-zA-Z0-9_-]+$/)
    const binary = atob(encoded.replace(/-/g, '+').replace(/_/g, '/'))
    expect(new TextDecoder().decode(Uint8Array.from(binary, character => character.charCodeAt(0)))).toBe(key)
  })
})
