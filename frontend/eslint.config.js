import js from '@eslint/js'
import pluginVue from 'eslint-plugin-vue'
import vueParser from 'vue-eslint-parser'
import tsParser from '@typescript-eslint/parser'
import tsPlugin from '@typescript-eslint/eslint-plugin'
import prettierConfig from 'eslint-config-prettier'

const featureModules = [
  'channels', 'clients', 'settings', 'observability', 'usage-journal', 'insights', 'memo',
  'extensions', 'extensions/mcp', 'extensions/skills', 'extensions/plugins', 'extensions/prompts'
]

// 父模块（如 extensions）只管自己的直属文件，子模块按各自规则检查。
const childModules = feature => featureModules.filter(other => other.startsWith(`${feature}/`))
const internalImportPattern = feature => {
  const children = childModules(feature).map(child => child.slice(feature.length + 1))
  return children.length ? `^@/features/${feature}/(?!(${children.join('|')})(/|$))` : `^@/features/${feature}/`
}

// 业务模块之间的静态导入使用公开出口；测试位于 testExample，可直接访问被测实现。
const featureImportRules = featureModules.map(feature => ({
  files: [`src/features/${feature}/**/*.{ts,vue}`],
  ignores: childModules(feature).map(child => `src/features/${child}/**`),
  rules: {
    'no-restricted-imports': ['error', {
      patterns: featureModules.filter(other => other !== feature).map(other => ({
        regex: internalImportPattern(other),
        message: '跨业务模块请使用该模块的公开出口，不直接引用内部文件。'
      }))
    }]
  }
}))

export default [
  ...featureImportRules,
  // 基础 JavaScript 推荐规则
  js.configs.recommended,

  // Vue 3 推荐规则
  ...pluginVue.configs['flat/recommended'],

  // Prettier 配置（禁用与 Prettier 冲突的规则）
  prettierConfig,

  // 全局配置
  {
    files: ['**/*.{js,ts,vue}'],
    languageOptions: {
      ecmaVersion: 'latest',
      sourceType: 'module',
      globals: {
        // 浏览器环境
        window: 'readonly',
        document: 'readonly',
        navigator: 'readonly',
        console: 'readonly',
        localStorage: 'readonly',
        sessionStorage: 'readonly',
        setTimeout: 'readonly',
        setInterval: 'readonly',
        clearTimeout: 'readonly',
        clearInterval: 'readonly',
        confirm: 'readonly',
        alert: 'readonly',
        prompt: 'readonly',
        fetch: 'readonly',
        URL: 'readonly',
        URLSearchParams: 'readonly',
        AbortController: 'readonly',
        AbortSignal: 'readonly',
        RequestInit: 'readonly',
        Response: 'readonly',
        Request: 'readonly',
        Headers: 'readonly',
        FormData: 'readonly',
        Blob: 'readonly',
        File: 'readonly',
        Event: 'readonly',
        FocusEvent: 'readonly',
        BeforeUnloadEvent: 'readonly',
        ReadableStream: 'readonly',
        KeyboardEvent: 'readonly',
        ClipboardEvent: 'readonly',
        MouseEvent: 'readonly',
        DragEvent: 'readonly',
        Node: 'readonly',
        // DOM API（按 lint 实际使用补全，R6 环境声明修正）
        HTMLElement: 'readonly',
        HTMLCanvasElement: 'readonly',
        HTMLFormElement: 'readonly',
        SVGGElement: 'readonly',
        CSS: 'readonly',
        structuredClone: 'readonly',
        HTMLButtonElement: 'readonly',
        atob: 'readonly',
        HTMLDivElement: 'readonly',
        HTMLImageElement: 'readonly',
        HTMLInputElement: 'readonly',
        HTMLTextAreaElement: 'readonly',
        HTMLSelectElement: 'readonly',
        HTMLDetailsElement: 'readonly',
        Storage: 'readonly',
        StorageEvent: 'readonly',
        Element: 'readonly',
        ResizeObserver: 'readonly',
        PointerEvent: 'readonly',
        WheelEvent: 'readonly',
        MediaQueryListEvent: 'readonly',
        MediaQueryList: 'readonly',
        CanvasRenderingContext2D: 'readonly',
        CanvasImageSource: 'readonly',
        Image: 'readonly',
        CustomEvent: 'readonly',
        FileReader: 'readonly',
        DOMException: 'readonly',
        TextDecoder: 'readonly',
        TextEncoder: 'readonly',
        Notification: 'readonly',
        NotificationOptions: 'readonly',
        AudioContext: 'readonly',
        requestAnimationFrame: 'readonly',
        cancelAnimationFrame: 'readonly',
        performance: 'readonly',
        crypto: 'readonly',
        getComputedStyle: 'readonly',
        matchMedia: 'readonly',
        history: 'readonly',
        location: 'readonly',
        addEventListener: 'readonly',
        removeEventListener: 'readonly'
      }
    }
  },

  // Node 构建脚本（scripts/*.mjs）：Node 环境全局（R6 环境声明修正）
  {
    files: ['scripts/**/*.mjs'],
    languageOptions: {
      ecmaVersion: 'latest',
      sourceType: 'module',
      globals: {
        console: 'readonly',
        process: 'readonly',
        URL: 'readonly',
        URLSearchParams: 'readonly',
        TextDecoder: 'readonly'
      }
    }
  },

  // TypeScript 文件配置
  {
    files: ['**/*.ts'],
    languageOptions: {
      parser: tsParser,
      parserOptions: {
        ecmaVersion: 'latest',
        sourceType: 'module'
      }
    },
    plugins: {
      '@typescript-eslint': tsPlugin
    },
    rules: {
      ...tsPlugin.configs.recommended.rules,
      // TypeScript 特定规则
      '@typescript-eslint/no-explicit-any': 'warn',
      '@typescript-eslint/no-unused-vars': [
        'warn',
        {
          argsIgnorePattern: '^_',
          varsIgnorePattern: '^_'
        }
      ],
      // TS 文件上关闭基础 no-unused-vars（TS-ESLint 官方要求）：
      // 基础规则不识别类型语法，对 interface 方法参数（API 契约文档）误报；
      // @typescript-eslint/no-unused-vars 带 AST 类型信息，接替全量检查。
      'no-unused-vars': 'off'
    }
  },

  // Vue 文件配置
  {
    files: ['**/*.vue'],
    languageOptions: {
      parser: vueParser,
      parserOptions: {
        ecmaVersion: 'latest',
        sourceType: 'module',
        parser: tsParser,
        extraFileExtensions: ['.vue']
      }
    },
    rules: {
      // Vue 3 特定规则
      'vue/multi-word-component-names': 'off', // 允许单词组件名
      'vue/no-v-html': 'warn', // 警告使用 v-html
      'vue/require-default-prop': 'off', // 不强制要求 prop 默认值
      'vue/require-explicit-emits': 'warn', // 建议显式声明 emits
      // 代码风格（与 Prettier 不冲突的规则）
      'vue/html-self-closing': [
        'error',
        {
          html: {
            void: 'always',
            normal: 'never',
            component: 'always'
          },
          svg: 'always',
          math: 'always'
        }
      ],
      'vue/max-attributes-per-line': 'off', // 由 Prettier 处理
      'vue/singleline-html-element-content-newline': 'off', // 由 Prettier 处理
      'vue/html-indent': 'off' // 由 Prettier 处理
    }
  },

  // 通用规则
  {
    rules: {
      // 代码质量
      'no-console': process.env.NODE_ENV === 'production' ? 'warn' : 'off',
      'no-debugger': process.env.NODE_ENV === 'production' ? 'error' : 'off',
      'max-lines-per-function': ['error', 160],
      // TS 文件（含 .vue 的 script）由 @typescript-eslint/no-unused-vars 接管：
      // 基础规则不识别类型语法，对 interface 方法参数（API 契约文档）误报。
      // 纯 JS（scripts/*.mjs）不经过 TS 配置块，保留基础规则。
      'no-unused-vars': 'off',
      'no-undef': 'error',
      'prefer-const': 'warn',
      'no-var': 'error',

      // 代码风格（不与 Prettier 冲突）
      'no-multiple-empty-lines': [
        'error',
        {
          max: 1,
          maxEOF: 0
        }
      ],
      'eol-last': ['error', 'always']
    }
  },

  // UI 确认统一使用组件，阻止原生弹窗重新混入。
  {
    files: ['src/**/*.{ts,vue,js}'],
    rules: {
      'no-restricted-globals': ['error',
        ...['confirm', 'alert', 'prompt'].map(name => ({ name, message: '使用 useConfirm + ConfirmDialog 或 useToast，禁止浏览器原生弹窗。' }))
      ],
      'no-restricted-properties': ['error',
        ...['window', 'globalThis', 'self'].flatMap(object => ['confirm', 'alert', 'prompt'].map(property => ({
          object, property, message: '使用 useConfirm + ConfirmDialog 或 useToast，禁止浏览器原生弹窗。'
        })))
      ]
    }
  },

  // 纯 JS 构建脚本：不经 TS 配置块，恢复基础 no-unused-vars。
  {
    files: ['scripts/**/*.mjs'],
    rules: {
      'no-unused-vars': [
        'warn',
        {
          argsIgnorePattern: '^_',
          varsIgnorePattern: '^_'
        }
      ]
    }
  },

  // 测试用例的 describe / 表驱动回调不受 160 行函数长度限制。
  {
    files: ['**/*.test.ts'],
    rules: {
      'max-lines-per-function': 'off'
    }
  },

  // 忽略文件
  {
    ignores: [
      'dist/**',
      'node_modules/**',
      '*.config.js',
      '*.config.ts',
      'coverage/**',
      '.vite/**',
      '.nuxt/**',
      '.output/**'
    ]
  }
]
