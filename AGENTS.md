# 仓库导航与规则

## 仓库导航

| 路径 | 职责 |
|---|---|
| `backend-go/` | Go 后端（改动前读[后端约定](backend-go/AGENTS.md)） |
| `frontend/` | Vue 管理台（改动前读[前端约定](frontend/AGENTS.md)） |
| `docs/` | 开发、架构、运维与专题文档 |
| `scripts/` | 门禁、架构检查、增量测试、产物复制、行尾与 `scripts/forest-assets/` 素材脚本 |
| `forest-assets/` | 森林素材清单、提示词与配置示例（原图与真实密钥不入仓） |
| `testExample/` | 前端正式测试（镜像 `src`）与测试分层清单；`scratch/` 为不入仓探索测试 |
| `.githooks/` | 规范化暂存文件行尾 |
| `.github/` | CI 门禁与 tag 发布工作流 |
| `.claude/` | 项目技能：`version-bump`、`github-release`，以及配套生图技能 `generate-image` |
| `dist/` | 本地构建产物（不入仓） |
| `CHANGELOG.md` | 版本变更记录 |
| `VERSION` | 当前版本号唯一入口 |

## 按任务阅读

| 任务 | 文档 |
|---|---|
| 写代码、补测试、改文档 | [规范与不变量](docs/规范与不变量.md) |
| 本地开发、构建、门禁、发布与素材 | [开发说明](docs/开发说明.md) |
| 跨模块改动、请求链路与数据归属 | [架构说明](docs/架构说明.md) |
| 部署、备份恢复、客户端文件与排查 | [运维说明](docs/运维说明.md) |
| 渠道、并发、协议参数、保活或指纹 | [渠道与协议](docs/渠道与协议.md) |
| 脱敏、恢复授权与命令审批 | [内容安全](docs/内容安全.md) |
| 依赖与工具链 | [技术栈](docs/技术栈.md) |

> 议题与分诊按 [GitHub Issues 约定](docs/agents/issue-tracker.md) 与[分诊标签](docs/agents/triage-labels.md)；术语与架构决策见[领域文档约定](docs/agents/domain.md)。

## 必须遵守

1. 提交前须暂存完整改动并通过统一门禁；发布前用 `node scripts/check.mjs --full` 验证暂存区隔离构建（见[开发说明](docs/开发说明.md#提交前检查)）。
2. 行尾按 `.gitattributes`：普通文本 CRLF；Go、shell、钩子与 `scripts/*.mjs` 用 LF。
3. 前端产物统一用 `scripts/copy-frontend.mjs` 复制；普通重构不升版本。
4. `.config/`、`.ccb_config/` 属运行数据/密钥目录，严禁提交或写入真实数据到文档。
5. 中英文 README 同步更新；文档分工见[规范与不变量](docs/规范与不变量.md#文档)。
