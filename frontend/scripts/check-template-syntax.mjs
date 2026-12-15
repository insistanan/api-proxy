// 编译校验 Vue 模板表达式：Prettier 在 semi:false 下会把多语句事件处理器拆行并去掉分号，
// 而 Vue 编译器只接受箭头函数体中的多语句。这里用 SFC 解析器提前拦截此类回归。
import fs from 'node:fs'
import path from 'node:path'
import { createRequire } from 'node:module'

const require = createRequire(import.meta.url)
const { parse } = require('vue/compiler-sfc')
const root = path.resolve(import.meta.dirname, '..', '..')
const files = []
const walk = dir => {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) walk(full)
    else if (entry.name.endsWith('.vue')) files.push(full)
  }
}
for (const dir of [path.join(root, 'frontend/src'), path.join(root, 'testExample/frontend')]) walk(dir)

const problems = []
for (const file of files) {
  const { errors } = parse(fs.readFileSync(file, 'utf8'), { filename: file })
  for (const error of errors) problems.push(`${path.relative(root, file)}: ${error.message}`)
}
if (problems.length) {
  console.error(problems.join('\n'))
  console.error('\n模板多语句事件处理器请写成箭头函数：@click="() => { a(); b() }"')
  process.exit(1)
}
console.log('[templates] OK')
