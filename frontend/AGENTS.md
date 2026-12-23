# Vue 管理台

页面改 `src/features/` 下的业务源码。[Vite](vite.config.ts) 每次构建都会清空 `backend-go/frontend/dist`。界面写用户能采取的操作和结果。

## 业务边界与请求

- 按[前端架构](../docs/开发/架构说明.md#前端架构)选入口。请求走 `@/api/<领域>`，契约类型从 `@/types` 引入，跨业务引用只走目标模块的 `index.ts`。`src/shared/` 只放跨业务共用能力。
- 控制台调用模型用 [proxyStreamRequest](src/shared/services/http.ts)，由后端注入代理凭据。改登录、请求或 SSE 时按[认证约定](../docs/开发/规范与不变量.md#前端)核对旧会话返回、上游 401 和流取消。
- 改渠道选项先按[渠道协议变更](../docs/开发/开发说明.md#修改渠道协议)核对后端支持方向和快速创建默认值。[联网搜索](../docs/功能/联网搜索.md)单独配置，不加入模型渠道列表。

## 编辑与保存

按[草稿约定](../docs/开发/规范与不变量.md#前端)分开表单、已保存基线和共享状态。保存普通设置分类时，参考[请求与日志](src/features/settings/composables/useGatewaySettings.ts)如何用 [settingsSaver 和 updateSettingsSection](src/features/settings/composables/reportSettingsSaveError.ts) 处理返回值。

| 保存结果 | 页面行为 |
|---|---|
| 明确未写入 | 保留草稿，指出错误。修订冲突时让用户比对最新值，保留其他分类的草稿。 |
| `committed: true`，或成功响应缺少已保存分类 | 标记 `reloadRequired`，重读生效值前阻止再次提交。 |
| 已拿到生效值 | 用返回值更新基线。后续刷新日志状态失败仍提示设置已保存。 |
| 连接中断，写入结果未知 | 提供重读途径。多文件操作逐项核对 `completedFiles`，避免重复写入。 |

[内容安全设置](src/features/settings/composables/useContentSafetySettings.ts)还需要读写修订指纹。改放行交互时一并检查[拦截记录的确认流程](../docs/开发/开发说明.md#修改放行列表)。

前端统一使用 npm，安装依赖执行 `npm ci`。修改 [package.json](package.json) 依赖时同步更新 [package-lock.json](package-lock.json)，依赖范围仅使用精确版本、`^` 或 `~`（超出时同步更新 [doc-contracts.mjs](../scripts/doc-contracts.mjs)）。

正式回归按[测试分层](../docs/开发/规范与不变量.md#测试)放在仓库根目录的 `testExample/frontend/`，镜像 `src/`；不要把 `*.test.ts` / `*.spec.ts` 放进 `src/`（[Vitest](vitest.config.ts) 不会收集，且会触发架构检查失败）。
