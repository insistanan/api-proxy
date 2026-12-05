// 测试目录位于 frontend 之外，ESLint 只检查配置所在目录内的文件，因此在这里复用前端规则。
export { default } from '../../frontend/eslint.config.js'
