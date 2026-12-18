import { defineConfig, loadEnv, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import { resolve } from 'path'

// 管理台为纯前端 SPA，不执行 SSR；阻断 vue3-apexcharts 在 onServerPrefetch 中动态拉入 apexcharts/ssr。
const stubApexChartsSSR: Plugin = {
  name: 'stub-apexcharts-ssr',
  enforce: 'pre',
  resolveId(source) {
    return source === 'apexcharts/ssr' ? '\0apexcharts-ssr-stub' : null
  },
  load(id) {
    return id === '\0apexcharts-ssr-stub' ? 'export default {}' : null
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

    plugins: [stubApexChartsSSR, vue(), tailwindcss()],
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
      outDir: '../backend-go/frontend/dist',
      emptyOutDir: true,
      // ApexCharts 单独拆包，页面继续按路由懒加载。
      chunkSizeWarningLimit: 600,
      // 确保资源路径正确
      assetsDir: 'assets',
      // 优化代码分割
      rollupOptions: {
        output: {
          manualChunks(id) {
            if (id.includes('/node_modules/apexcharts/') || id.includes('/node_modules/vue3-apexcharts/')) {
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
