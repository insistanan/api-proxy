# 前端约定

改前端前先看[规范与不变量](../docs/规范与不变量.md#前端)；开发与构建命令见[开发说明](../docs/开发说明.md)。

## `src/` 目录

| 路径 | 职责 |
|---|---|
| `App.vue`、`main.ts`、`router/` | 应用入口、路由与插件装配 |
| `app/`、`app/layout/` | 应用级装配、顶栏、导航与跨业务流程 |
| `api/` | 分领域业务接口（从 `@/api/<领域>` 引入，`index.ts` 仅保留兼容契约） |
| `features/channels/` | 渠道、分组、模型映射与渠道弹窗 |
| `features/observability/` | 网关对话、日志、上下文快照、命令审核与通知 |
| `features/insights/` | 复盘与画像（`review`）、群聊（`groupchat`）与共同设置（`settings`） |
| `features/usage-journal/` | 用量手账、热力图、每日票据、连续森林（`forest/render`）与计时 |
| `features/settings/` | 网关、伪装、提示词与内容安全设置 |
| `features/clients/` | 六类客户端配置与本机会话阅读器（`history`） |
| `features/extensions/` | MCP、Skills、Plugins 与提示词库（`prompts/`）的视图、状态与分享工具，统一入口在 `app/pages` |
| `features/memo/` | 备忘录文本卡片、待办状态分区与附件管理 |
| `shared/` | 跨业务复用组件（`ui/`、`components/`）、`theme/`、composables、HTTP/认证 Store 与工具 |
| `types/` | 前后端契约类型（不依赖业务服务） |
| `styles/` | Tailwind 入口、基础样式、字体与语义主题令牌 |

## 组织与边界

- **分层方向**：遵循 `types → shared → api / features → app`（由 `scripts/arch-check.mjs` 守卫循环依赖与分层）。`shared` 仅放跨 feature 复用的通用能力，不得反向依赖 `features` 或 `app`。
- **公开出口**：跨 feature 静态导入必须走模块 `index.ts`（由 ESLint 守卫）；新增 feature 时同步更新 `eslint.config.js`。
- **静态资源**：favicon 与字体放 `frontend/public/`；Vite 打包资源跟随所属 feature，跨模块共用再放 `src/assets/`。
- **测试位置**：单元测试统一放在仓库根目录 `testExample/frontend/`（镜像 `src` 目录），统一用 `@/` 引用被测源码。
- **协议入口定义**：七类模型渠道的 `ApiTab` 在 `types/channel.ts`，`API_TABS` 在 `features/channels/services/channel-api.ts`。联网搜索单独使用 `features/channels/views/SearchChannelsView.vue`，不添加虚拟模型。
