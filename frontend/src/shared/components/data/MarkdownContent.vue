<template>
  <div class="history-markdown min-w-0 space-y-3 [overflow-wrap:anywhere]">
    <template v-for="(block, index) in blocks" :key="index">
      <HistoryDiff
        v-if="block.kind === 'code' && ['diff', 'patch'].includes(block.language ?? '')"
        :text="block.text"
      />
      <HistoryCode v-else-if="block.kind === 'code'" :text="block.text" :language="block.language" />
      <hr v-else-if="block.kind === 'rule'" class="border-border" />
      <div
        v-else-if="block.kind === 'table'"
        tabindex="0"
        role="region"
        aria-label="表格"
        class="overflow-x-auto rounded-control border border-border"
      >
        <table class="w-full border-collapse text-sm">
          <thead class="bg-muted">
            <tr>
              <th
                v-for="(cell, cellIndex) in block.header"
                :key="cellIndex"
                class="border-b border-border px-3 py-2 text-left font-medium"
              >
                <InlineText :text="cell" />
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, rowIndex) in block.rows" :key="rowIndex">
              <td v-for="(cell, cellIndex) in row" :key="cellIndex" class="border-b border-border px-3 py-2 align-top">
                <InlineText :text="cell" />
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <component :is="block.tag" v-else :class="block.className"><InlineText :text="block.text" /></component>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, defineComponent, h } from 'vue'
import HistoryCode from '@/shared/components/data/CodeContent.vue'
import HistoryDiff from '@/shared/components/data/DiffContent.vue'

const props = defineProps<{ text: string }>()

// 用 Vue 文本节点渲染外部会话内容，不解释 HTML；链接只允许公开网页协议。
const InlineText = defineComponent({
  props: { text: { type: String, required: true } },
  setup(inlineProps) {
    return () => {
      const pieces = inlineProps.text.split(/(`[^`\n]+`|\*\*[^*\n]+\*\*|\[[^\]\n]+\]\([^)\s]+\))/g)
      return h(
        'span',
        pieces.map(piece => {
          if (piece.startsWith('`') && piece.endsWith('`'))
            return h('code', { class: 'rounded-control bg-muted px-1 font-mono text-sm' }, piece.slice(1, -1))
          if (piece.startsWith('**') && piece.endsWith('**')) return h('strong', piece.slice(2, -2))
          const link = /^\[([^\]]+)\]\(([^)]+)\)$/.exec(piece)
          if (link && /^https?:\/\//i.test(link[2] ?? ''))
            return h(
              'a',
              { href: link[2], target: '_blank', rel: 'noopener noreferrer', class: 'text-primary underline' },
              link[1]
            )
          return piece
        })
      )
    }
  }
})

const blocks = computed(() => {
  const result: Array<{
    kind: string
    text: string
    tag: string
    className: string
    language?: string
    header?: string[]
    rows?: string[][]
  }> = []
  let fence = '',
    language = '',
    code: string[] = [],
    paragraph: string[] = []
  const flush = () => {
    if (paragraph.length)
      result.push({ kind: 'text', text: paragraph.join('\n'), tag: 'p', className: 'whitespace-pre-wrap leading-7' })
    paragraph = []
  }
  const lines = props.text.split('\n')
  const cells = (line: string) =>
    line
      .trim()
      .replace(/^\|/, '')
      .replace(/\|$/, '')
      .split('|')
      .map(cell => cell.trim())
  for (let index = 0; index < lines.length; index++) {
    const line = lines[index] ?? ''
    if (fence) {
      const closing = line.trim()
      if (closing.length >= fence.length && [...closing].every(character => character === fence[0])) {
        result.push({ kind: 'code', text: code.join('\n'), language, tag: 'pre', className: '' })
        fence = ''
        code = []
      } else code.push(line)
      continue
    }
    const start = /^\s*(`{3,}|~{3,})([\w-]*)/.exec(line)
    if (start) {
      flush()
      fence = start[1] ?? '```'
      language = start[2] ?? ''
      continue
    }
    if (!line.trim()) {
      flush()
      continue
    }
    const separator = lines[index + 1]
    if (line.includes('|') && separator && cells(separator).every(cell => /^:?-{3,}:?$/.test(cell))) {
      flush()
      const header = cells(line),
        rows: string[][] = []
      index++
      while (lines[index + 1]?.trim() && lines[index + 1]?.includes('|')) {
        index++
        rows.push(cells(lines[index] ?? ''))
      }
      result.push({ kind: 'table', text: '', tag: 'table', className: '', header, rows })
      continue
    }
    const heading = /^(#{1,6})\s+(.+)$/.exec(line)
    if (heading) {
      flush()
      result.push({
        kind: 'heading',
        text: heading[2] ?? '',
        tag: `h${heading[1]?.length ?? 2}`,
        className: 'font-semibold text-lg leading-8'
      })
      continue
    }
    if (/^\s*(?:---+|\*\*\*+)\s*$/.test(line)) {
      flush()
      result.push({ kind: 'rule', text: '', tag: 'hr', className: '' })
      continue
    }
    if (/^\s*>\s?/.test(line)) {
      flush()
      result.push({
        kind: 'quote',
        text: line.replace(/^\s*>\s?/, ''),
        tag: 'blockquote',
        className: 'border-l-2 border-border pl-3 text-muted-foreground'
      })
      continue
    }
    const list = /^\s*(?:[-*+]\s+|\d+[.)]\s+)(.+)$/.exec(line)
    if (list) {
      flush()
      result.push({ kind: 'list', text: `• ${list[1] ?? ''}`, tag: 'p', className: 'pl-3 leading-7' })
      continue
    }
    paragraph.push(line)
  }
  if (fence) result.push({ kind: 'code', text: code.join('\n'), language, tag: 'pre', className: '' })
  flush()
  return result
})
</script>
