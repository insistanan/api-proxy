# AGENTS.md

## 仓库导航

| 路径 | 职责 |
|---|---|
| `backend-go/` | Go 后端，先读 [后端约定](backend-go/AGENTS.md) |
| `frontend/` | Vue 管理台，先读 [前端约定](frontend/AGENTS.md) |
| `docs/` | 开发、架构和规范文档，新增文档放这里 |
| `deploy/` | 发布用固定资源清单与 schema，如本地向量模型预设 |
| `scripts/` | 全量门禁、前端产物复制、行尾维护 |
| `.githooks/` | 提交前规范化暂存文件的行尾 |
| `.github/` | tag 发布构建与 draft release |
| `.claude/` | 项目技能：version-bump、github-release 等 |
| `dist/` | 本地构建产物，不入仓 |
| `CHANGELOG.md` | 中文功能史料，版本变更以此为准 |
| `VERSION` | 当前版本号的唯一文件入口 |

## 按需阅读

- 日常开发：[开发说明](docs/开发说明.md)。
- 写代码前：[规范与不变量](docs/规范与不变量.md)。
- 跨模块改动前：[架构说明](docs/架构说明.md)。
- 依赖与版本问题：[技术栈](docs/技术栈.md)。
- 前端主题与组件维护：[前端设计系统与主题](docs/前端设计系统与主题.md)。
- 用量手账与森林规则：[个人森林与用量手账](docs/个人森林与用量手账方案.md)。

## Agent skills

### Issue tracker

读取、创建或更新议题时，按 [GitHub Issues 约定](docs/agents/issue-tracker.md)操作。

### Triage labels

分诊时按 [状态标签映射](docs/agents/triage-labels.md)选择标签。

### Domain docs

涉及领域术语或架构决策时，按[单一上下文（single-context）约定](docs/agents/domain.md)查阅术语表和 ADR。

## 必须遵守

1. 提交前暂存完整改动并通过全量门禁。
2. Windows 工作区使用 CRLF；Go、shell、钩子和 `scripts/*.mjs` 使用 LF，遵循 `.gitattributes` 和行尾脚本。
3. 前端产物用 `scripts/copy-frontend.mjs` 复制。
4. 普通重构提交不自动升版本。
5. `.config/`、`.ccb_config/` 含运行数据或密钥，绝不能提交或写入文档。

修改 `README.md` 或 `README-en.md` 时同步更新另一份，确保两份只差语言，事实、限制、步骤和示例一致。
