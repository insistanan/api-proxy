import assert from 'node:assert/strict'
import test from 'node:test'
import { headingAnchors, protocolFacts, satisfies } from '../scripts/doc-contracts.mjs'

test('协议事实从当前入口和严格校验中提取', () => {
  const facts = protocolFacts()
  assert.equal(facts.length, 7)
  for (const kind of ['embeddings', 'decisions']) {
    const fact = facts.find(item => item.kind === kind)
    assert.deepEqual(fact?.services, ['openai'])
    assert.deepEqual(fact?.routes, [`/v1/${kind}`])
  }
})

test('标题锚点保留中文、编译标记和重复标题序号', () => {
  assert.deepEqual(
    [
      ...headingAnchors(
        '## 思考强度（`reasoningEffort`）\n## Windows（无 make）手动构建\n## Windows（无 make）手动构建'
      )
    ],
    ['思考强度reasoningeffort', 'windows无-make手动构建', 'windows无-make手动构建-1']
  )
})

test('npm 锁定版本遵守 manifest 版本范围', () => {
  for (const [version, range, expected] of [
    ['7.3.5', '^7.3.1', true],
    ['8.0.0', '^7.3.1', false],
    ['0.7.9', '^0.7.1', true],
    ['0.8.0', '^0.7.1', false],
    ['0.0.2', '^0.0.1', false],
    ['0.9.0', '^0', true],
    ['0.0.9', '^0.0', true],
    ['0.1.0', '^0.0', false],
    ['4.9.0', '4', true],
    ['5.0.0', '4', false],
    ['1.3.0', '~1.2.3', false],
    ['1.2.9', '~1.2.3', true],
    ['1.2.4', '1.2.3', false]
  ])
    assert.equal(satisfies(version, range), expected, `${version} / ${range}`)
  assert.throws(() => satisfies('1.0.0', 'workspace:*'), /未支持的依赖范围/)
})
