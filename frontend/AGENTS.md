# 前端约定

## src 目录

| 路径 | 职责 |
|---|---|
| `App.vue`、`main.ts`、`router/` | 应用入口、路由与插件装配 |
| `app/`、`app/layout/` | 应用级流程、顶栏、导航、版本入口；允许组合业务模块 |
| `api/` | 聚合业务接口，页面和 Store 可从 `@/api` 引用 |
| `features/channels/` | 渠道、渠道池、模型映射、渠道弹窗状态 |
| `features/observability/` | 网关对话、本机会话阅读器、日志、对话复盘与提问画像、上下文快照、命令审核与通知 |
| `features/groupchat/` | 「主人不在家」群聊、鉴权图片、成员资料与头像 |
| `features/usage-journal/` | 用量账本启用、年度热力图、每日票据、连续森林和人的计时；forest/render 管图集、相机与 Canvas 绘制 |
| `features/settings/` | 网关、伪装、提示词与内容安全设置 |
| `features/clients/` | Claude Code / Codex（GPT）/ OpenCode / pi-agent / DSH 配置 |
| `features/extensions/` | mcp、skills、plugins，各自维护视图与服务；统一 Tab 入口在 app/pages |
| `shared/` | 通用组件、composables、HTTP / health / version、认证与偏好 Store、工具 |
| `shared/ui/` | 项目维护的基础控件，复杂交互使用 Reka UI |
| `shared/components/` | 跨业务的组合组件，按 layout、overlay、feedback、data、domain 归档 |
| `shared/theme/` | 外观偏好、预设、根节点同步、主题面板、图表颜色适配 |
| `types/` | 前后端契约类型，不依赖业务服务 |
| `styles/`、`styles/theme/` | Tailwind CSS 入口、基础样式、字体声明及主题令牌 |

静态 favicon 和字体放 `frontend/public/`；需经 Vite 处理的资源跟随所属 feature，跨 feature 共用时再建 `src/assets/`。

业务文件跟随所属 feature，只创建实际需要的 views / components / services 等子目录。shared 不依赖 features、app 或业务 API 门面；跨模块编排放应用入口或 app。业务服务调用 shared HTTP 层，契约类型从 `@/types` 获取。

`shared` 只放跨 feature 复用的通用组件与能力；只在单个 feature 内多处复用的组件仍归该 feature。不要仅因组件被复用就抽象成通用 API，抽象应能明确消除重复且不隐藏业务语义。组件分类已有多层结构时沿用职责目录，不为单文件新增子目录。

跨业务静态导入走模块公开出口（index.ts），由 ESLint 检查。模块内部、测试和应用装配可直引实现；新增业务模块同步 eslint.config.js 的模块列表。分层方向（types、shared、api、features）和运行时循环依赖由 `scripts/arch-check.mjs` 检查。

单元测试不放在 `src` 内，统一放在仓库根目录 `testExample/frontend/`，目录镜像 `src`（如 `src/shared/utils/format.ts` 对应 `testExample/frontend/shared/utils/format.test.ts`），被测代码一律用 `@/` 引用。`frontend/vitest.config.ts` 负责把测试里的裸模块按 `src` 位置解析，`vi.mock('vue-router')` 等写法照常可用。

七种渠道协议的 `ApiTab` 在 `types/channel.ts`，`API_TABS` 在 `features/channels/services/channel-api.ts`。
