import { describe, expect, it } from 'vitest'
import { resolveParameters, validParameter } from '@/features/agentflow/utils/parameters'
import type { AgentFlowInput } from '@/types/agent-flow'

function graph(content: string): AgentFlowInput {
  return {
    name: '{{标题}}',
    nodes: [
      { id: 'task', kind: 'task', x: 0, y: 0, content, paths: ['{{目录}}/notes.txt'] },
      { id: 'agent', kind: 'agent', x: 0, y: 0, model: '{{模型}}' },
      { id: 'workspace', kind: 'workspace', x: 0, y: 0, workspacePath: '{{目录:path}}' }
    ],
    edges: []
  }
}

describe('编排启动参数', () => {
  it('同名参数只收集一次，从模型与路径字段推断类型，替换不改写模板或递归解析', () => {
    const input = graph('{{目录}}：{{任务}}，{{数量:number}}，{{开关:boolean}}')
    const { fields } = resolveParameters(input)
    expect(fields.map(({ name, kind }) => [name, kind])).toEqual([
      ['目录', 'path'],
      ['任务', 'text'],
      ['数量', 'number'],
      ['开关', 'boolean'],
      ['模型', 'model']
    ])
    const values = ['D:/work', '$& {{目录}}', '0', 'false', 'provider/example']
    const { snapshot } = resolveParameters(
      input,
      fields.map((field, index) => ({ ...field, value: values[index] }))
    )
    expect(snapshot.name).toBe('{{标题}}')
    expect(snapshot.nodes[0].content).toBe('D:/work：$& {{目录}}，0，false')
    expect(snapshot.nodes[0].paths).toEqual(['D:/work/notes.txt'])
    expect(snapshot.nodes[1].model).toBe('provider/example')
    expect(snapshot.nodes[2].workspacePath).toBe('D:/work')
    expect(input.nodes[0].paths).toEqual(['{{目录}}/notes.txt'])
  })

  it.each(['{{}}', '{{  }}', '{{名称:other}}', '{{目录:number}}', '{{名称:model}}{{名称:boolean}}'])(
    '拒绝无效或冲突参数 %s',
    content => {
      expect(() => resolveParameters(graph(content))).toThrow()
    }
  )

  it('零与否是有效值，拒绝空值、非有限数字和未知布尔值', () => {
    expect(validParameter({ name: '数', kind: 'number', value: '0' })).toBe(true)
    expect(validParameter({ name: '数', kind: 'number', value: '1e999' })).toBe(false)
    expect(validParameter({ name: '开关', kind: 'boolean', value: 'false' })).toBe(true)
    expect(validParameter({ name: '开关', kind: 'boolean', value: 'yes' })).toBe(false)
    expect(validParameter({ name: '模型', kind: 'model', value: '  ' })).toBe(false)
  })
})
