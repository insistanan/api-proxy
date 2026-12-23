import { defineConfig, loadEnv, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import { extname, resolve, sep } from 'node:path'
import { readdirSync, readFileSync, writeFileSync, unlinkSync } from 'node:fs'
import { brotliCompressSync, brotliDecompressSync, constants } from 'node:zlib'

const outDir = resolve(__dirname, '../backend-go/frontend/dist')

const textAssets: Record<string, string> = {
  '.js': 'application/javascript',
  '.css': 'text/css',
  '.svg': 'image/svg+xml',
  '.json': 'application/json'
}

// 压缩和预览共用资源类型表，浏览器始终请求原始文件名。
const embeddedAssets: Plugin = {
  name: 'embedded-assets',
  writeBundle({ dir }, bundle) {
    if (!dir) throw new Error('缺少管理台构建输出目录')
    for (const name of Object.keys(bundle)) {
      if (!name.startsWith('assets/') || !textAssets[extname(name)]) continue
      const path = resolve(dir, name)
      const plain = readFileSync(path)
      if (plain.length < 1024) continue
      const encoded = brotliCompressSync(plain, { params: { [constants.BROTLI_PARAM_QUALITY]: 11 } })
      if (encoded.length >= plain.length) continue
      writeFileSync(`${path}.br`, encoded)
      unlinkSync(path)
    }
  },
  configurePreviewServer(server) {
    // 预览不经过网关，只在启动时解压一次，不向嵌入目录回写原文件。
    const dir = resolve(server.config.root, server.config.build.outDir, 'assets')
    const files = new Map<string, Uint8Array>()
    for (const file of readdirSync(dir, { recursive: true })) {
      if (!file.endsWith('.br')) continue
      const name = '/assets/' + file.slice(0, -3).split(sep).join('/')
      if (textAssets[extname(name)]) files.set(name, brotliDecompressSync(readFileSync(resolve(dir, file))))
    }
    server.middlewares.use((req, res, next) => {
      const name = req.url?.split('?')[0]
      if (!name || (req.method !== 'GET' && req.method !== 'HEAD')) return next()
      const body = files.get(name)
      if (!body) return next()
      res.setHeader('Content-Type', textAssets[extname(name)])
      res.setHeader('Content-Length', body.byteLength)
      res.end(req.method === 'HEAD' ? undefined : body)
    })
  }
}

export default defineConfig(({ mode }) => {
  // 加载环境变量
  const env = loadEnv(mode, process.cwd(), '')

  const frontendPort = parseInt(env.VITE_FRONTEND_PORT || '5173')
  const backendUrl = env.VITE_PROXY_TARGET || 'http://localhost:3000'

  return {
    // 使用绝对路径，适配 Go 嵌入式部署
    base: '/',

    plugins: [embeddedAssets, vue(), tailwindcss()],
    resolve: {
      alias: {
        '@': resolve(__dirname, 'src')
      }
    },
    server: {
      port: frontendPort,
      proxy: {
        '/api': {
          target: backendUrl,
          changeOrigin: true
        },
        '/v1': {
          target: backendUrl,
          changeOrigin: true
        },
        '/v1beta': {
          target: backendUrl,
          changeOrigin: true
        },
        '/health': {
          target: backendUrl,
          changeOrigin: true
        }
      }
    },
    build: {
      outDir,
      emptyOutDir: true,
      // Chart.js 单独拆包，页面继续按路由懒加载。
      chunkSizeWarningLimit: 600,
      // 确保资源路径正确
      assetsDir: 'assets',
      // 优化代码分割
      rollupOptions: {
        output: {
          manualChunks(id) {
            if (id.includes('/node_modules/chart.js/')) {
              return 'charts-vendor'
            }
            if (id.includes('/node_modules/@mdi/js/')) {
              return 'mdi-icons'
            }
            if (
              id.includes('/node_modules/vue/') ||
              id.includes('/node_modules/vue-router/') ||
              id.includes('/node_modules/pinia/')
            ) {
              return 'vue-vendor'
            }
            return undefined
          }
        }
      }
    }
  }
})
