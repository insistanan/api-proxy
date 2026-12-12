import { beforeEach, describe, expect, it } from 'vitest'
import {
  clearAllScrollPositions,
  getSavedScrollPosition,
  saveScrollPosition,
  scrollKeyForRoute
} from '@/router/scrollMemory'

describe('scrollMemory', () => {
  beforeEach(() => {
    clearAllScrollPositions()
  })

  it('按路径和 tab 参数生成独立的记忆键', () => {
    expect(scrollKeyForRoute({ path: '/channels/messages', query: {} })).toBe('/channels/messages')
    expect(scrollKeyForRoute({ path: '/skills', query: { tab: 'mcp' } })).toBe('/skills?tab=mcp')
    expect(scrollKeyForRoute({ path: '/conversations', query: { tab: 'claude' } })).toBe('/conversations?tab=claude')
  })

  it('保存和读取正整数滚动位置并归一化负值', () => {
    saveScrollPosition('/logs', 482.6)
    expect(getSavedScrollPosition('/logs')).toBe(483)

    saveScrollPosition('/logs', -20)
    expect(getSavedScrollPosition('/logs')).toBe(0)
  })

  it('分开设置分类并将默认页签与无参数入口合并', () => {
    expect(scrollKeyForRoute({ path: '/settings', query: { section: 'network' } })).toBe('/settings?section=network')
    expect(scrollKeyForRoute({ path: '/settings', query: { section: 'appearance' } })).toBe('/settings')
    expect(scrollKeyForRoute({ path: '/conversations', query: { tab: 'gateway' } })).toBe('/conversations')
  })
})
