import type { AgentFlowInput } from '@/types/agent-flow'

type InputKind = 'text' | 'number' | 'path' | 'model' | 'boolean'
export interface Parameter {
  name: string
  kind: InputKind
  value: string
}

// 只替换指定字段；参数是普通文本，不执行表达式，也不二次解析用户输入。
const TOKEN = /\{\{([^{}\r\n]*)\}\}/g
const PARAMETER = /^([^:]{1,80}?)(?::(text|number|path|model|boolean))?$/

export function resolveParameters(graph: AgentFlowInput, values: Parameter[] = []) {
  const fields = new Map<string, Parameter>()
  function fill(text?: string, defaultKind: InputKind = 'text') {
    return text?.replace(TOKEN, (token: string, raw: string) => {
      const match = PARAMETER.exec(raw.trim())
      if (!match) throw new Error(`启动参数格式无效：${token}`)
      const name = match[1].trim()
      if (!name) throw new Error('启动参数名称不能为空')
      const kind = (match[2] as InputKind | undefined) ?? defaultKind
      const existing = fields.get(name)
      if (existing && existing.kind !== kind && kind !== 'text' && existing.kind !== 'text')
        throw new Error(`参数「${name}」类型冲突`)
      const value = values.find(field => field.name === name)?.value.trim() ?? ''
      fields.set(name, { name, kind: kind === 'text' && existing ? existing.kind : kind, value })
      return value || token
    })
  }
  const nodes = graph.nodes.map(node => ({
    ...node,
    content: fill(node.content),
    workspacePath: fill(node.workspacePath, 'path'),
    model: fill(node.model, 'model'),
    thinkingLevel: fill(node.thinkingLevel),
    images: node.images?.slice(),
    paths: node.paths?.map(path => fill(path, 'path') ?? '')
  }))
  const edges = graph.edges.map(edge => ({ ...edge }))
  return { snapshot: { ...graph, nodes, edges }, fields: Array.from(fields.values()) }
}

export function validParameter(field: Parameter) {
  const value = field.value.trim()
  if (!value) return false
  if (field.kind === 'number') return Number.isFinite(Number(value))
  if (field.kind === 'boolean') return ['true', 'false'].includes(value)
  return true
}
