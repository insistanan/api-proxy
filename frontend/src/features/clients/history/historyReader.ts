import type { HistoryBlock, HistoryMessage, HistoryPage } from '@/types/agent-history'

export type ReaderMode = 'all' | 'dialogue' | 'changes'

export function isVisibleBlock(block: HistoryBlock, mode: ReaderMode) {
  switch (mode) {
    case 'dialogue':
      return block.kind === 'text' || block.kind === 'image'
    case 'changes':
      return block.kind === 'diff' || (block.kind === 'tool_call' && /edit|write|patch/i.test(block.name ?? ''))
    default:
      return true
  }
}

export function visibleBlocks(message: HistoryMessage, mode: ReaderMode) {
  return message.blocks.map((block, index) => ({ block, index })).filter(({ block }) => isVisibleBlock(block, mode))
}

export function jumpMode(mode: ReaderMode, message: HistoryMessage, blockIndex?: number): ReaderMode {
  const blocks = visibleBlocks(message, mode)
  const isVisible = blockIndex === undefined ? blocks.length > 0 : blocks.some(item => item.index === blockIndex)
  return isVisible ? mode : 'all'
}

export function revealHit(target: HTMLElement) {
  const reader = target.closest<HTMLElement>('[data-history-reader]')
  if (!reader) return
  const rect = target.getBoundingClientRect()
  reader.scrollTop +=
    rect.top - reader.getBoundingClientRect().top - Math.max(0, (reader.clientHeight - rect.height) / 2)
}

// 目录按整份记录的消息下标递增，滚动定位只需找到不晚于目标的最后一轮。
export function turnPosition(turns: HistoryPage['turns'], index: number) {
  let low = 0
  let high = turns.length
  while (low < high) {
    const middle = Math.floor((low + high) / 2)
    if (turns[middle].index <= index) low = middle + 1
    else high = middle
  }
  return low - 1
}
