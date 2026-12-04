# 管理面板优化计划 TODO 清单

> 对应方案文档：`docs/优化方案计划.md`
> 规则：每完成一项即把 `- [ ]` 更新为 `- [x]`，并同步刷新下方进度表。

## 总进度概览

| 阶段 | 内容 | 进度 |
|---|---|---|
| Phase 1 | P0 缺陷止血与数据口径修复 | 6 / 6 |
| Phase 2 | 导航、滚动位置记忆与全站骨架统一 | 5 / 5 |
| Phase 3 | 按钮体系、可点击性与防误触升级 | 5 / 5 |
| Phase 4 | 核心页面精简与内容展示优化 | 12 / 12 |
| Phase 5 | 跨主题可调样式引擎与 9 套主题精修 | 10 / 10 |
| **合计** | **全量目标** | **38 / 38** |

---

## Phase 1：P0 缺陷止血与数据口径修复

- [x] **T1.1 修复内容安全关闭时 `/api/security/gate/pending` 高频轮询**
  - 涉及：`frontend/src/features/observability/components/GatePendingNotification.vue` 及内容安全状态同步
  - 标准：内容安全关闭时不发出轮询请求；开启保存后立即恢复；切后台标签页自动暂停或降频。
- [x] **T1.2 修复全站下拉框空值显示 Bug（对话页「类型」、OpenCode 页「模型协议」等）**
  - 涉及：`frontend/src/shared/ui/select/Select.vue`、`ConversationToolbar.vue`、`ProxyProtocolPicker.vue` / `OpenCodeView.vue`
  - 标准：所有下拉框初始态均有明确默认文案或占位符，不出现空白选择框。
- [x] **T1.3 修复平均输出速度极端值失真口径（如 `59,703 /s`）**
  - 涉及：请求统计/日志聚合与展示（`backend-go` 统计口径、`RequestStatsPanel.vue`、`StatsMetricCards.vue`、`RequestLogsView.vue`）
  - 标准：非流式或生成耗时极短的缓冲响应不拉爆均值，单条与统计卡片展示口径合理且可解释。
- [x] **T1.4 修复模态抽屉/弹窗与背景快捷菜单穿透叠屏问题**
  - 涉及：`frontend/src/shared/ui/overlay/Overlay.vue`、`Dialog.vue`、`Menu.vue`、`NotificationCenter.vue`
  - 标准：打开任意模态弹窗/抽屉时自动关闭其他 Popover/Menu，遮罩可靠拦截底层点击。
- [x] **T1.5 消除对话框无障碍标题重复（`对话框` / 重复主标题）**
  - 涉及：`frontend/src/shared/ui/overlay/Dialog.vue`、`AppDialog.vue`、`ThemePanel.vue`
  - 标准：DOM 与辅助树中每个 Dialog 只有一个准确反映业务语义的标题节点。
- [x] **T1.6 优化 GitHub 版本检查 404 静默降级与报错噪音**
  - 涉及：`frontend/src/shared/services/version.ts`、`frontend/src/app/layout/VersionBadge.vue`
  - 标准：仓库无 Release 返回 404 时不在 Console 报 Error/Warning，界面呈现中性状态且支持按需重试/关闭自动检查。

---

## Phase 2：导航、滚动位置记忆与全站骨架统一

- [x] **T2.1 移动端主导航改造为分组抽屉/下拉菜单（桌面端保持 17 项平铺展开）**
  - 涉及：`frontend/src/app/layout/AppNavigation.vue`、`AppHeader.vue`
  - 标准：桌面端 17 个入口完整平铺易点击；窄屏（如 `<= 768px`）切换为按 4 大分组展示的抽屉/面板菜单，无需反复横滑。
- [x] **T2.2 实现跨页面切换滚动位置记忆与异步内容补滚恢复**
  - 涉及：`frontend/src/router/index.ts`、`frontend/src/router/scrollMemory.ts`（新增）、`frontend/src/App.vue`
  - 标准：在长页面（如渠道页、日志页、Skills 页）滚至中部切到其他页再切回时，自动恢复原滚动位置；用户主动滚动时立即停止自动恢复；再次点击当前激活顶栏项可平滑回顶部。
- [x] **T2.3 统一全站 `PageHeader` 风格，消除不一致的灰色标题底板**
  - 涉及：`frontend/src/shared/components/layout/PageHeader.vue` 及用量、对话、日志、客户端配置、拓展视图
  - 标准：全站所有一级页面页头视觉一致、无突兀灰矩形底块，垂直间距紧凑统一。
- [x] **T2.4 统一全站版心最大宽度**
  - 涉及：`frontend/src/App.vue`、`UsageJournalView.vue`、`SettingsView.vue`
  - 标准：在各主导航 Tab 间切换时，内容区左右边界对齐，不再出现忽宽忽窄跳动。
- [x] **T2.5 统一全站列表分页栏与筛选生效机制**
  - 涉及：`frontend/src/shared/ui/data/Pagination.vue`、`RequestLogsView.vue`、`BlockedLogsView.vue`、`ConversationsView.vue`
  - 标准：分页栏统一位于列表卡片底部且信息结构一致；筛选条布局规整，消除 `/blocked-logs` 的错位 `重置` 与体验割裂的大 `应用` 按钮。

---

## Phase 3：按钮体系、可点击性与防误触升级

- [x] **T3.1 重构按钮三档层级与 `tonal` 对比度，消灭裸文字操作按钮**
  - 涉及：`frontend/src/shared/ui/button/Button.vue`、`frontend/src/shared/ui/variants.ts` 及流量统计、免费分组、消息中心、用量、拦截、编辑渠道等视图
  - 标准：`Primary / Secondary / Ghost` 区分清晰；`模型列表 / 测试延迟 / 发现 Skill / 一键连接本代理` 不再像禁用态；`筛选 / 只看未读 / 测试通知 / 同步模型 / 重置 / 取消` 均有清晰交互边界。
- [x] **T3.2 强化分段控制器与筛选胶囊的选中态辨识度**
  - 涉及：`frontend/src/shared/ui/button/ToggleGroup.vue`、`RequestStatsPanel.vue`、`StatsTrendChart.vue`
  - 标准：在亮/暗全部 9 套主题下，时间段、图表维度、视图切换等分段控件激活项一眼可辨。
- [x] **T3.3 渠道状态徽章防误触改造**
  - 涉及：`ChannelStatusBadge.vue`、`ChannelOrchestration.vue`、`ChannelPoolGrid.vue`
  - 标准：`活跃 / 熔断` 状态标签改为只读展示（悬停显示状态说明），暂停/恢复改为明确可控操作，杜绝误点熔断。
- [x] **T3.4 精简渠道快捷菜单并修复锚点定位**
  - 涉及：`ChannelQuickMenu.vue`、`frontend/src/shared/ui/overlay/Menu.vue`
  - 标准：菜单项清晰分组、`复制渠道` 改名 `克隆渠道`、首位/末位禁用无意义的 `抢优先级 / 置底`；菜单就近锚定不遮挡顶栏。
- [x] **T3.5 高危破坏性操作视觉隔离统一**
  - 涉及：`RequestLogsView.vue`、`ConversationTable.vue`、`BlockedLogsView.vue`、`SkillsTable.vue`
  - 标准：清理、清空、删除按钮采用统一警示态样式，与常规操作留出明显间距或分隔线。

---

## Phase 4：核心页面精简与内容展示优化

- [x] **T4.1 渠道搜索与状态快筛前移至分组工具栏，消除悬浮球遮挡**
  - 涉及：`ChannelPoolGrid.vue`、`ChannelsView.vue`、`AppQuickActions.vue`
  - 标准：分组工具栏直接提供搜索框（支持 `/` / `Ctrl+K`）与 `全部 / 活跃 / 熔断` 快筛；取消遮挡右侧删除图标的常驻 FAB。
- [x] **T4.2 渠道分组双列瀑布流均衡分配与单分组全宽**
  - 涉及：`ChannelPoolGrid.vue`
  - 标准：单分组全宽铺满；多分组按渠道条数贪心分列，消除右侧大面积留白。
- [x] **T4.3 渠道概览口径说明、故障转移开关强区分与卡片信息减噪**
  - 涉及：`ChannelsView.vue`、`ChannelOrchestration.vue`、`ChannelPoolGrid.vue`、`FreeChannelPool.vue`
  - 标准：清晰解释总渠道与调度池活跃分母差异；`自动故障转移` 开启态高亮清晰；`openai / claude` 协议标签去重复外链；免费分组支持折叠且视觉统一。
- [x] **T4.4 流量统计工具栏合行与图表 0 值点降噪**
  - 涉及：`RequestStatsPanel.vue`、`StatsTrendChart.vue`
  - 标准：工具栏两行合并单行消除空白；连续 0 值折线不再渲染密集空心圆点。
- [x] **T4.5 编辑渠道弹窗首屏优化与弹窗内测试能力**
  - 涉及：`ChannelEditorDialog.vue`、`ChannelDetailedForm.vue`、`ChannelApiKeysFields.vue`
  - 标准：`基础URL` 默认紧凑自适应高度让「模型与路由」露在首屏；密钥添加按钮与输入框对齐；支持弹窗内快捷测试连接/拉取模型。
- [x] **T4.6 模型列表抽屉宽度、行高与视觉风格统一**
  - 涉及：`ChannelTableDrawer.vue`、`ModelAvailabilityPanel.vue`
  - 标准：收窄至合理宽度（如 `min(1120px, 88vw)`），头部视觉与当前主题弹窗一致，行高更紧凑，状态标签带悬停口径提示。
- [x] **T4.7 对话页精简：合并双重搜索框与优化表格列展示**
  - 涉及：`ConversationWorkspace.vue`、`ConversationToolbar.vue`、`ConversationTable.vue`、`WorkspaceTabs.vue`
  - 标准：合并「本机搜索」与「对话搜索」为统一带范围切换的搜索栏；合并重复标题/摘要列，释放列宽完整展示模型与渠道路由；支持行点击查看详情。
- [x] **T4.8 日志页首屏瘦身（首屏展示从 3 行提升至 7+ 行）**
  - 涉及：`RequestLogsView.vue`
  - 标准：导出/清理移至页头；筛选栏紧凑收拢；`成功 200` 不折行、URL 单行省略，单行高度明显压缩。
- [x] **T4.9 拦截页筛选网格对齐与页面精简**
  - 涉及：`BlockedLogsView.vue`、`BlockedLogsFilters.vue`
  - 标准：筛选条件与操作按钮对齐规范，空态与表格比例协调。
- [x] **T4.10 拓展 / Skills 页大瘦身（首屏从 1 行提升至 6+ 行）**
  - 涉及：`ExtensionsWorkspace.vue`、`SkillsView.vue`、`SkillsLocationsPanel.vue`、`SkillsFilterBar.vue`
  - 标准：合并双层页头；8 个按钮收敛为主/次按钮 + 更多菜单；11 张目录卡片默认折叠或紧凑化，消除与来源下拉框重复。
- [x] **T4.11 客户端配置页体验升级（脏态吸底保存 + 已最新横幅折叠）**
  - 涉及：`ToolInstallBanner.vue`、`ClaudeCodeView.vue`、`OpenCodeView.vue`、`GptView.vue`、`PiAgentView.vue`、`DshView.vue`
  - 标准：已最新时折叠安装命令卡片为单行状态条；有未保存修改时显示吸底保存栏（支持保存/放弃）。
- [x] **T4.12 设置页默认项修正与用量页细节打磨**
  - 涉及：`SettingsView.vue`、`GatewaySettingsSection.vue`、`ContentSafetySettingsSection.vue`、`UsageJournalView.vue`、`UsageCalendar.vue`
  - 标准：设置页默认激活首项，关闭总开关时不留空白底部占位框；热力图补齐星期标签并降噪。

---

## Phase 5：跨主题可调样式引擎与 9 套主题精修

- [x] **T5.1 设计并落地全主题通用「表面通透度」与分层派生令牌**
  - 涉及：`frontend/src/styles/theme/surfaces.css`、`tokens.css`、`sultan.css`
  - 标准：所有 6 种卡片材质（`flat / soft / raised / glass / bold / antique`）全部响应通透度调节，并按卡片、分组、嵌套、弹窗、菜单、顶栏、控件分层派生，带安全可读下限。
- [x] **T5.2 按钮、输入框、分段控件与抽屉全面接入主题材质/通透度/圆角参数**
  - 涉及：`Button.vue`、`ToggleGroup.vue`、`Input.vue`、`Select.vue`、`Card.vue`、`surfaces.css`、`radius.css`
  - 标准：调节任意外观参数（主题色、卡片质感、圆角、通透度）时，卡片、按钮、输入框、浮层同步呈现符合当前主题气质的协调变化，且不破坏对比度。
- [x] **T5.3 顶栏拆分一键明暗切换按钮 + 重构外观主题面板布局**
  - 涉及：`ThemeTrigger.vue`、`ThemePanel.vue`、`catalog.ts`
  - 标准：顶栏支持一步切换亮/暗；面板顶部置顶 `亮色 | 暗色 | 跟随系统` 分段控件；9 套一键主题 3 列排布并补齐全部描述；主题色改色卡直选、圆角改分段按钮；全材质下通透度选项皆可用且实时预览。
- [x] **T5.4 暗色模式全主题 3 级 Surface 亮度阶梯调优**
  - 涉及：`palettes.css`、`sultan.css`、`surfaces.css`
  - 标准：全部主题在暗色模式下「画布背景 / 分组容器 / 渠道卡片」层次分明，无糊成一片问题。
- [x] **T5.5 精修「苏丹秘卷」亮/暗主题**
  - 涉及：`sultan.css`、`FreeChannelPool.vue`、`ChannelTableDrawer.vue`
  - 标准：亮色画布次级字对比度达标、免费分组与模型列表抽屉延续酒红/暗金眉条、`info` 色融入复古暖调；暗色卡槽凹陷感清晰、次级按钮暖金细边提神。
- [x] **T5.6 精修「跃色」亮/暗主题**
  - 涉及：`palettes.css`、`surfaces.css`、`ChannelOrchestration.vue` / `ChannelPoolGrid.vue`
  - 标准：外层分组与主按钮保留撞色粗边+硬阴影，内部子卡片改为轻描边（hover 亮出青柠边），降低多卡压迫感；暗色荧光粉饱和度微调柔和。
- [x] **T5.7 精修「清岚」与「流光玻璃」亮/暗主题**
  - 涉及：`palettes.css`、`surfaces.css`、`decorations.css`
  - 标准：清岚亮色画布增加轻雾蓝灰托底、暗色主按钮采用深青蓝底白字；流光玻璃亮色增强柔和光晕使透光明显、暗色增加顶部 `1px` 内高光提升玻璃质感。
- [x] **T5.8 精修「方正工作台」亮/暗主题**
  - 涉及：`palettes.css`、`decorations.css`
  - 标准：网格线透明度降低约一半减少莫尔纹干扰；主题玫红与删除/错误红色相明显拉开。
- [x] **T5.9 精修「落日 / 森林 / 砚墨 / 海浪」亮/暗主题与分组眉条**
  - 涉及：`palettes.css`、`ChannelPoolGrid.vue`
  - 标准：解决森林暗色主绿与活跃绿撞色、落日亮色主橙与熔断色接近的问题；非苏丹主题分组头部增加轻 tinted 眉条提升扫视效率。
- [x] **T5.10 全量回归验收（单测 + `scripts/check.mjs` + Playwright 多主题/多分辨率巡检）**
  - 涉及：全站关键路由、9 主题 × 亮/暗、1440px / 1024px / 390px 断点、通透度多档位
  - 标准：门禁全绿、Console 无新增错误、核心交互与视觉问题全部闭环。
