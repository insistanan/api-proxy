// Package proxycore 编排 Messages、Responses、Gemini、Chat 和 Images 的代理请求。
//
// 各协议通过 ProtocolSpec 提供差异逻辑，共用请求处理、上游尝试和故障转移流程。
// 文件按职责划分，阅读时可以从以下入口开始：
//
//   - 入口/分派：protocol.go（RunProxyRequest + ProtocolSpec）
//   - 请求处理：request.go（渠道/提示词/签名清理、发送与网络追踪）、
//     request_log.go（入站日志采集）
//   - 单次上游尝试：upstream_attempt.go 定义调用契约、状态、错误分类与观测；
//     同前缀的 _keys 处理候选准备与重试循环，_outcomes 负责结果归类与兼容重试，
//     _mapped 负责显式目标渠道、响应读取与交付收尾，_image_compress 负责历史图片压缩
//   - 故障转移：failover_classify（重试分类、兼容探测与审核重试）、
//     failover_error（全部失败时的错误响应）、upstream_failover（候选模型映射）、
//     multi_channel_failover（多渠道循环）
//   - 会话观测：conversation.go（注册表读写）、conversation_identity.go
//     （身份/指纹解析）
//
// 本包依赖 safety/pipeline 提供的内容安全错误类型和钩子管线。
// 公共流式交付位于 internal/api/streams，Messages 事件链位于其 messages 子包，
// 由各协议端点调用，proxycore 只处理返回结果。
package proxycore
