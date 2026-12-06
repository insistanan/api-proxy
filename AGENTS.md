# AGENTS.md

## 仓库导航

| 路径 | 职责 |
|---|---|
| `backend-go/` | Go 后端，先读 [后端约定](backend-go/AGENTS.md) |
| `frontend/` | Vue 管理台，先读 [前端约定](frontend/AGENTS.md) |
| `docs/` | 开发、架构和规范文档，新增文档放这里 |
| `scripts/` | 门禁、架构边界检查、增量测试判定、临时 Go 测试运行、前端产物复制、行尾维护；`scripts/forest-assets/` 是素材生成、打包与校验工具 |
| `forest-assets/` | 森林素材生产清单、画风提示词与本地配置示例；原图和密钥配置不入仓 |
| `testExample/` | 前端正式测试（`frontend/` 镜像 `src`）、测试分层清单 `tiers.json`；`scratch/` 放临时探索测试，不入仓 |
| `.githooks/` | 提交前规范化暂存文件的行尾 |
| `.github/` | PR/push CI 门禁与 tag 发布构建、draft release |
| `.claude/` | 项目技能：version-bump、github-release 等 |
| `dist/` | 本地构建产物，不入仓 |
| `CHANGELOG.md` | 中文功能史料，版本变更以此为准 |
| `VERSION` | 当前版本号的唯一文件入口 |

## 按需阅读

- 日常开发：[开发说明](docs/开发说明.md)。
- 写代码前：[规范与不变量](docs/规范与不变量.md)。
- 跨模块改动前：[架构说明](docs/架构说明.md)。
- 依赖与版本问题：[技术栈](docs/技术栈.md)。

## Agent skills

### Issue tracker

读取、创建或更新议题时，按 [GitHub Issues 约定](docs/agents/issue-tracker.md)操作。

### Triage labels

分诊时按 [状态标签映射](docs/agents/triage-labels.md)选择标签。

### Domain docs

涉及领域术语或架构决策时，按[单一上下文（single-context）约定](docs/agents/domain.md)查阅术语表和 ADR。

## 必须遵守

1. 提交前暂存完整改动并通过门禁；发布前用 `node scripts/check.mjs --full` 验证暂存区隔离构建（CI 默认执行）。
2. Windows 工作区使用 CRLF；Go、shell、钩子和 `scripts/*.mjs` 使用 LF，遵循 `.gitattributes` 和行尾脚本。
3. 前端产物用 `scripts/copy-frontend.mjs` 复制。
4. 普通重构提交不自动升版本。
5. `.config/`、`.ccb_config/` 含运行数据或密钥，绝不能提交或写入文档。

修改 `README.md` 或 `README-en.md` 时同步更新另一份，确保两份只差语言，事实、限制、步骤和示例一致。
