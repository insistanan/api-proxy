import assert from 'node:assert/strict'
import test from 'node:test'
import { documentedPostRoutes, headingAnchors, readmeFacts, satisfies } from '../scripts/doc-contracts.mjs'

test('README 提取健康端点、所有变量及相对文档路径', () => {
  const facts = readmeFacts(
    '`GET /health` `ENABLE_WEB_UI` `GOMEMLIMIT` `ENV` [Windows](docs/开发说明.md#windows无-make手动构建)'
  )
  assert.deepEqual(facts.endpoints, ['GET /health'])
  assert.deepEqual(facts.variables, ['ENABLE_WEB_UI', 'ENV', 'GOMEMLIMIT'])
  assert.deepEqual(facts.links, ['docs/开发说明.md'])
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

test('代理端点展开图片路径并区分 GET 和 POST', () => {
  const routes = documentedPostRoutes(
    '`POST /v1/images/{generations,edits,variations}` `/v1/responses/compact` `POST /v1beta/models/*` `GET /health`'
  )
  assert.deepEqual([...routes].sort(), [
    '/v1/images/edits',
    '/v1/images/generations',
    '/v1/images/variations',
    '/v1/responses/compact',
    '/v1beta/models/*'
  ])
  assert.throws(() => documentedPostRoutes('`POST /v1/{images,models}/{new,old}`'), /未支持的 README 端点表达式/)
  assert.equal(
    documentedPostRoutes('| `GET /v1beta/models`、`/v1beta/models/*model` | 模型目录 |\n`/v1/responses/compact`').size,
    0
  )
})

test('两个锁文件分别遵守 manifest 版本范围', () => {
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
