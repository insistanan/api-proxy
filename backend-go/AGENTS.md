# Go 后端

同一职责先放在同包，依赖方向或生命周期不同再拆包。新增包前按[分层边界](../docs/开发/架构说明.md#进程与模块)核对 [arch_test.go](arch_test.go) 的包分类和允许的依赖。增删受管目录时同步[目录登记](../docs/开发/开发说明.md#变更工程配置时)。

## 请求与交付

- 从 [setupHTTP](cmd/server/app_routes.go) 区分管理和代理路由。[registerProxyHandlers](cmd/server/app_routes_proxy.go) 同时挂到外部和控制台，模型目录与 Token 估算由外层独立注册。新增端点时确认挂载范围和实际执行鉴权的位置。
- 改转发前核对[协议方向](../docs/功能/渠道与协议.md#协议兼容边界)和[安全覆盖范围](../docs/功能/内容安全.md#防护边界与局限)。从对应 `api` 处理器的 [ProtocolSpec](internal/proxycore/protocol.go) 追到构建和交付两端。联网搜索另走 [SearchWeb](internal/proxycore/web_search.go)。
- SSE 开始交付后不重发整次请求。改取消、重试或换渠时，按[后端红线](../docs/开发/规范与不变量.md#后端红线)逐个检查提前返回路径。参考[多渠道故障转移](internal/proxycore/multi_channel_failover.go)如何在本轮结束时归还许可，区分响应已处理、是否换渠和渠道健康。

## 配置与文件

写配置只改候选副本，修订冲突时保留外部改动。先查[配置提交点](../docs/开发/架构说明.md#配置提交点)，再决定能否回滚。通用配置接口用 [WriteSaveError](internal/api/common/common.go) 区分冲突和已提交状态。保留专用接口原有的错误契约。

- `config.json` 使用[严格 JSON 解码](internal/infra/config/config_migration.go)（拒绝未知字段）。新增或调整持久化字段时，核对默认迁移、[cloneConfig](internal/infra/config/config.go) 深拷贝，以及回退旧版时的 `omitempty` 影响。删除渠道只保留 [ChannelStatusDeleted](internal/infra/config/channel_set.go) 占位以稳定索引，不直接缩减切片。
- 涉及 Skills 目录迁移时，参考 [UpdateSettings](internal/api/admin/settings/settings.go)。配置未提交才回滚，已提交则完成迁移收尾并报告错误。
- 涉及放行列表时，按[两条写入路径](../docs/开发/开发说明.md#修改放行列表)检查启动恢复、热重载和配置导出。只读 `config.json` 看不到完整规则。

## 随包分发的文件

- 管理台构建产物由 [webassets.go](webassets.go) 以 `//go:embed all:frontend/dist` 嵌入，不入仓且不手改。首次克隆或 `make clean` 后执行 `go test` / `go build` 前，先在仓库根目录运行 `make embed-frontend`（或在 `frontend/` 运行 `npm run build`）生成该目录。
- 内置技能改 [skills 源目录](internal/clients/officialskills/skills)，不改客户端安装副本。新增文件核对 [assets.go](internal/clients/officialskills/assets.go) 的 `go:embed` 匹配范围和 `Catalog` 中的技能独立版本。
- [复盘提示词](internal/insights/prompts/review.md)由 [prompts.go](internal/insights/prompts.go) 嵌入。只评价 `userText` 中的用户表达，助手输出、工具结果和环境信息只作上下文。
