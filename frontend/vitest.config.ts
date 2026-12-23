import { defineConfig, mergeConfig, type Plugin } from 'vitest/config'
import { resolve, relative, isAbsolute } from 'path'
import viteConfig from './vite.config'

// 正式前端测试集中在仓库根目录 testExample/frontend，镜像 src 的目录结构；
// testExample/temptest/frontend 放临时探索测试，用 --dir 显式运行。
const testExampleRoot = resolve(__dirname, '..', 'testExample')
const testRoot = resolve(testExampleRoot, 'frontend')
const srcEntry = resolve(__dirname, 'src', 'main.ts')

const isInside = (dir: string, file: string) => {
  const rel = relative(dir, file)
  return rel !== '' && !rel.startsWith('..') && !isAbsolute(rel)
}

// 测试目录不在 frontend 下，裸模块名需按 src 的位置解析：否则会找不到依赖，
// 或解析出与业务代码不同的模块 ID，导致 vi.mock 无法替换业务代码引用的同一模块。
function resolveBareImportsFromSrc(): Plugin {
  return {
    name: 'test-example-resolve-from-src',
    enforce: 'pre',
    async resolveId(source, importer, options) {
      if (
        !importer ||
        source.startsWith('.') ||
        source.startsWith('/') ||
        source.startsWith('@/') ||
        source.startsWith('\0')
      )
        return null
      if (!isInside(testExampleRoot, importer.split('?')[0])) return null
      return this.resolve(source, srcEntry, { ...options, skipSelf: true })
    }
  }
}

export default defineConfig(env =>
  mergeConfig(viteConfig(env), {
    plugins: [resolveBareImportsFromSrc()],
    server: { fs: { allow: [__dirname, testExampleRoot] } },
    test: {
      dir: testRoot,
      include: ['**/*.test.ts'],
      // 浏览器存储由 jsdom 隔离，避免 Node 的实验 WebStorage 同名全局抢先占位。
      execArgv: process.allowedNodeEnvironmentFlags.has('--no-experimental-webstorage')
        ? ['--no-experimental-webstorage']
        : []
    }
  })
)
