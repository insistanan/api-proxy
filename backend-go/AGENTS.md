# Go 后端

同一职责先放在同包，依赖方向或生命周期不同再拆包。新增包前看[分层边界](../docs/架构说明.md#进程与模块)，涉及受管目录时同步[目录登记](../docs/开发说明.md#变更工程配置时)。

## 请求与持久化

- 从 [app_routes_proxy.go](cmd/server/app_routes_proxy.go) 找入口。`registerProxyHandlers` 同时挂到外部和控制台；模型目录和 Token 估算在外层单独注册。改转发前核对[协议兼容表](../docs/渠道与协议.md#协议兼容边界)和[安全覆盖范围](../docs/内容安全.md#防护边界与局限)。
- 判断能否重试，分别看上游是否已执行、本地是否已提交、客户端是否已收到内容。SSE 开始交付后不重发整次请求。按[后端红线](../docs/规范与不变量.md#后端红线)检查取消和提前返回时的资源释放、健康记录。
- 写配置只改候选副本，修订冲突时保留外部改动。提交后收尾失败也要把 `committed` 传给管理台。涉及文件迁移时，参考 [UpdateSettings](internal/api/admin/settings/settings.go) 如何根据提交结果决定回滚还是完成 Skills 目录迁移。

## 随包分发的文件

- 内置技能改 [skills 源目录](internal/clients/officialskills/skills)，不改客户端安装副本。新增文件要核对 [assets.go](internal/clients/officialskills/assets.go) 的 `go:embed` 匹配范围和 `Catalog` 中的技能独立版本。
- [复盘提示词](internal/insights/prompts/review.md)由 [prompts.go](internal/insights/prompts.go) 嵌入。只评价 `userText` 中的用户表达，助手输出、工具结果和环境信息只作上下文。
