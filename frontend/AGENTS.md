# Vue 管理台

页面改 `src/features/` 下的业务源码。Vite 构建时会清空 `backend-go/frontend/dist`，不要在那里修页面。界面只写用户能采取的操作和结果。

改编辑流程前读[草稿与认证约定](../docs/规范与不变量.md#前端)。以[请求与日志](src/features/settings/composables/useGatewaySettings.ts)为例，按保存结果决定下一步：

- 未写入：保留草稿，提示具体错误。
- 返回 `committed: true`，或请求成功却没返回所保存的设置分类：沿用 [settingsSaver 和 updateSettingsSection](src/features/settings/composables/reportSettingsSaveError.ts)，先重新加载，禁止直接再提交。
- 已拿到生效值：用它更新基线。后续刷新日志状态失败时明确告知已保存，不让用户重提。

跨业务调用按[前端架构](../docs/架构说明.md#前端架构)选择领域 API 和模块出口。只有跨业务共用的交互才放入 `src/shared/`。

改渠道选项先按[渠道协议变更](../docs/开发说明.md#修改渠道协议)核对后端支持范围。[联网搜索](../docs/渠道与协议.md#联网搜索)单独配置，不加入模型渠道列表。

补回归按[测试分层](../docs/规范与不变量.md#测试)放在仓库根目录的 `testExample/frontend/`，镜像 `src/` 目录结构。[Vitest](vitest.config.ts) 默认只收集该目录下的 `*.test.ts`。
