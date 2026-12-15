# api-proxy

<p align="center">简体中文 | <a href="README-en.md">English</a></p>

api-proxy 是一个自托管 LLM API 网关，将多协议代理、上游渠道调度、客户端配置与调用观测打包进单个 Go 二进制。单端口同时提供代理 API 与 Vue 管理台，运行时无需 Node.js 或外部数据库。

面向个人或小范围信任环境，方便在一处管理多种 AI 编程客户端和上游供应商。代理 API 与管理台分别使用 `PROXY_ACCESS_KEY` 和 `PROXY_LOGIN_KEY`，不提供多用户、角色或租户隔离；旧配置首次创建登录密码须先验证代理密钥，建议完成初始化后再分发代理密钥。

[快速开始](#快速开始) · [API 端点](#核心端点一览) · [开发与文档](#开发与文档导航) · [当前版本](VERSION) · [更新记录](CHANGELOG.md)

## 主要功能

**代理网关与可观测**

- **统一接入与协议转换**：接入 Claude、OpenAI（Chat / Responses）、Gemini 与图片接口（限制见[协议兼容边界](docs/渠道与协议.md#协议兼容边界)）；Embeddings 与 Decisions 保持原生协议并按渠道改写指定字段。Chat 转 Messages 保留审核拒绝语义，工具身份或索引无效时显式报错。
- **渠道推理模式**可跟随请求、强制开启或强制关闭。按转换后的对话上游提供 GPT Fast、持续思考（Responses）或 Claude Fast（Messages），详见[渠道推理模式](docs/渠道与协议.md#渠道推理模式)。
- **高可用调度**：按分组选路，支持故障转移、双层熔断、分支与共享上游并发限流、会话绑定、URL 测速排序及 Key 命名，详见[渠道与协议](docs/渠道与协议.md)。
- **内容安全与命令审核**：支持敏感内容阻断或本地可逆脱敏，并可对危险命令启用 AI + 人工审批。凭据检测会区分 Token 计数与访问令牌，仍会检查计数字段的内容。拦截记录按会话合并重复脱敏和审计命中，显示累计次数、最近请求和命中位置。已关联本地映射的记录可查看脱敏原文。
- **可观测、快捷测试与定时任务**：用 SQLite 记录运行、调用与拦截日志（支持管理台与 `api-proxy logs` 查询）；在会话轨迹中可按轮次将全部保留的调用导出为 JSON，包含新增输入、模型回复和工具调用。支持模型快捷测试和联网搜索测试，在设置页集中管理定时周期与清理任务。模型列表用图标显示视觉、工具与思考能力，并展示实测吐字速度和指纹排名第一的模型，悬停指纹可查看完整排名。指纹参考库按本地缓存时间每 7 天刷新，下载失败告警并保留旧库，1 小时后随下次检测重试。

**客户端与效率工作台**

- **[Messages 思考与历史](docs/渠道与协议.md#messages-思考与历史)** 支持在 OpenCode V2 按模型配置历史思考签名，在渠道扩展参数中选择兼容接口的思考档位，并按上游尝试查看历史回传、签名、字符数和整流重试。
- **客户端与拓展管理**：一站式维护 Claude Code、Codex（GPT 页）、OpenCode、pi-agent、DSH 与 Antigravity CLI 配置（含版本检查与客户端伪装），统一管理 MCP、Skills、原生插件与本机会话；支持在「Skills → 官方技能」按需安装 `generate-image` 和 `web-research` 并导出/恢复 Skills 与 MCP（MCP 导出含真实凭据），范围与迁移见[客户端与拓展](docs/运维说明.md#客户端与拓展)和[官方技能与拓展迁移](docs/运维说明.md#官方技能与拓展迁移)。
- **官方技能图片生成**默认使用 `gpt-image-2`。在「设置 → 官方 Skill 设置」中，可从「模型建议」里启用 `Images` 的模型和网关返回的模型中选择，也可手动输入模型名。
- **智能搜索** 在 Skills、MCP、提示词与备忘录中提供「智能搜索」与「关键词」两种模式。智能搜索依次执行 BM25 初筛（最多 10 条）、向量匹配（有对应向量索引且不满 10 条时）与 AI 意图补充（仍不满 10 条时尝试补满到 5–10 条，非强制，不调用联网搜索协议）；Skills 仅索引名称与摘要，避免整篇正文噪音。可在搜索设置或 Embeddings 页下载并启用本地多语言、中文或英文模型，也可选择远程向量渠道与独立 AI 补充模型（或跟随全局 AI）。支持查看下载进度和存储路径、续传或卸载模型，并在卸载全部模型后清理共享推理环境。[索引与模型管理](docs/运维说明.md#智能搜索与索引)
- **提示词库与提示词链**：按标签沉淀、搜索与复制提示词，通过分享码或 JSON 预览去重导入；拖动或依次点击输出、输入端口建立多对多连线。选中节点后可拖动边缘或四角调整卡片大小。提示词链自动保存草稿，手动保存为记录。可直接删除未保存的副本或已保存的记录，也可将编辑中的记录还原到上次保存的版本。首次初始化提供产品方案、促销文案两个示例模板，可直接编辑或删除。套用模板会创建独立记录，也可将当前画布存为新模板。
- **备忘录与待办**：保存自由文本与附件，按四种状态管理待办，支持搜索与图片预览（卡片存 SQLite，附件独立落盘于 `Memo/`）。
- **用量手账、复盘与群聊**：开启用量手账后查看年度热力图、每日票据与连续森林；汇总本机历史与网关日志生成对话复盘和提问画像；启用「主人不在家」后，模型可基于会话摘要在群聊中互动并支持成员独立选路。

> **使用提示**：内容安全、自动复盘与群聊默认关闭；定时模型指纹检测默认每 2 小时发一次真实上游请求，可能产生费用。内容安全不覆盖所有入口，见[防护边界与局限](docs/内容安全.md#防护边界与局限)。跨协议不支持的能力会显式报错，模型指纹结果仅供参考。

## 快速开始

### 1. 选择部署方式

**Docker 部署（推荐）**

先在 [docker-compose.yml](docker-compose.yml) 同目录 `.env` 或宿主环境中设置 `PROXY_ACCESS_KEY` 与独立的 `PROXY_LOGIN_KEY`（缺任一项 Compose 会拒绝启动），再执行：

```bash
docker compose up -d
```

管理宿主机客户端或持久化 Skills 前，先看[容器持久化说明](docs/运维说明.md#客户端与拓展)；镜像与源码 tag 的对应关系见[产物与发布](docs/开发说明.md#产物与发布)。

**下载预编译二进制**

从 [Releases](https://github.com/insistanan/api-proxy/releases) 下载对应平台产物（Linux / macOS / Windows，支持 amd64 与 arm64）直接运行：

```bash
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

**从源码构建**

需要 Go、Node.js、npm 与 `make`（版本见[环境与工具链](docs/开发说明.md#环境与工具链)；Windows 无 `make` 见[手动构建步骤](docs/开发说明.md#windows无-make手动构建)）。在仓库根目录执行：

```bash
npm --prefix frontend ci
make build
```

产物输出到 `dist/api-proxy-go`。

### 2. 完成首次初始化

启动后打开 `http://localhost:3000`。直接运行二进制且本地无 `.env` 时，程序会自动生成默认配置（端口 `3000`、两项密钥留空），由界面引导填写代理密钥与独立的浏览器密码（已有代理密钥时会先验证原密钥）。保存后即刻生效：客户端用 `PROXY_ACCESS_KEY`，浏览器用 `PROXY_LOGIN_KEY`。改端口请编辑 `.env` 中的 `PORT` 并重启，详尽规则见[控制台密码](docs/运维说明.md#控制台密码)。

### 3. 跑通第一次调用

1. 登录管理台，切换到客户端对应的入口协议（Claude Code 选 Messages，Codex 选 Responses，Chat 兼容客户端选 Chat）。
2. 新建渠道，选定上游协议、填入上游地址与 Key，例如将客户端模型名 `demo-chat` 映射到已确认可用的上游模型并保存；若需客户端从模型目录导入，把对应分组的模型匹配词设为 `demo-chat`（见[模型目录](docs/渠道与协议.md#模型目录与-token-估算)）。
3. 先用渠道的「快捷测试」确认模型能正常回复——URL 测速只测网络可达性，不能代替模型调用测试。
4. 在客户端填入网关基地址、`PROXY_ACCESS_KEY` 与上一步的模型名：Claude Code 通常填 `http://localhost:3000`，OpenAI 兼容客户端填 `http://localhost:3000/v1`，**不要**拼完整请求路径（远程部署换为客户端可达地址）。发出首条消息后到「日志」核对命中的渠道。

手头暂无上游 Key 时，也可以先用模型名 `free` 体验[内置免费池](docs/渠道与协议.md#内置免费池)（可用性取决于第三方上游）。

## 启动设置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `PROXY_ACCESS_KEY` | 空 | 代理 API 专用密钥；可在 UI 首次填写，未配置前拒绝代理请求，生产模式拒绝公开示例值。 |
| `PROXY_LOGIN_KEY` | 空 | 浏览器控制台与管理接口的独立密码；未设置时由 UI 引导创建，已有代理密钥的 API 不受影响。 |
| `ENABLE_WEB_UI` | `true` | 设为 `false` 关闭管理台与管理接口，仅保留代理 API 和 `/health`。 |
| `PORT` | `3000` | 监听端口；改 `.env` 后重启生效。 |
| `ENV` | `production` | 设为 `development` 时仅监听 `127.0.0.1`。 |
| `LOG_LEVEL` | `info` | 运行日志级别（随附 Compose 文件设为 `warn`）。 |
| `LOG_TO_CONSOLE` | `false` | 是否同步输出运行日志到终端。 |
| `GOMEMLIMIT` / `GOGC` | `256MiB` / `50` | Go 运行时软内存上限与 GC 百分比（可在 `.env` 调整或设为 `off`）。 |

运行配置与数据库默认位于工作目录 `.config/`。正文采集、超时、请求体上限与 CORS 等策略在管理台「设置 → 请求与日志」修改（旧环境变量只在旧版缺字段迁移时兜底，不覆盖已有设置）。

## 核心端点一览

| 端点 | 用途 |
|---|---|
| `POST /v1/messages`、`/v1/messages/count_tokens` | Claude Messages（含流式）与本地 Token 估算 |
| `POST /v1/responses`、`/v1/responses/compact` | OpenAI Responses 与历史压缩 |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | 图片生成、编辑与变换 |
| `POST /v1/embeddings`、`/v1/decisions` | 向量嵌入与决策（保持原生协议） |
| `POST /v1/search`, `POST /v1/search/read` | [联网搜索、能力查询与网页正文读取](docs/渠道与协议.md#联网搜索)。预设与自定义渠道均支持快捷测试和单独配置出站代理。 |
| `GET /v1/models`、`/v1/models/*model` | 模型目录与详情，支持入口筛选 |
| `GET /v1beta/models`、`/v1beta/models/*model` | Gemini 模型目录与详情 |
| `/api/*`、`/admin/*` | 管理接口（经 `x-api-key` 传 `PROXY_LOGIN_KEY`；初始化端点除外） |
| `GET /health` | 公开健康检查 |

## 开发与文档导航

`docs/` 下的详细文档为简体中文，对应当前分支源码；默认分支可能包含尚未发布的改动，使用 Release 二进制时请对照对应 tag 的文档与变更记录。参与贡献见[开发说明](docs/开发说明.md#参与贡献)。

| 文档 | 内容 |
|---|---|
| [开发说明](docs/开发说明.md) | 工具链环境、本地开发、构建、门禁、发布与森林素材 |
| [运维说明](docs/运维说明.md) | 备份迁移、客户端与拓展、升级回退与排查 |
| [架构说明](docs/架构说明.md) | 模块边界、请求链路与数据归属 |
| [渠道与协议](docs/渠道与协议.md) | 并发控制、协议参数、缓存保活、指纹与搜索 |
| [内容安全](docs/内容安全.md) | 脱敏还原、命令审核与覆盖边界 |
| [规范与不变量](docs/规范与不变量.md) | 开发约束、测试分层与性能基线 |
| [AGENTS.md](AGENTS.md) | 仓库协作约定 |
| [CHANGELOG.md](CHANGELOG.md) | 版本变更记录 |

## 致谢

感谢所有参与开发、反馈问题与分享经验的贡献者和用户。

- 社区交流：[LINUX DO](https://linux.do/)

## 开源协议

[MIT](LICENSE) © 2025 wangyusong、2026 insistanan
