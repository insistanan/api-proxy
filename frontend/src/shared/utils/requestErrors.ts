// 展示名与存储值分离：筛选、下钻和导出始终保留原码，历史记录不按文案猜测原因。
const ERROR_LABELS: Record<string, string> = {
  stream_incomplete: '流结束时缺少完成事件',
  sse_truncated: 'SSE 事件被截断',
  sse_invalid: 'SSE 事件格式无效',
  stream_error: '上游流内报错',
  stream_idle_timeout: '流式响应空闲超时',
  stream_read_failed: '上游流读取中断',
  empty_response: '上游返回空回复',
  incomplete_response: '上游回复未完成',
  error_envelope: '成功状态中含错误',
  response_truncated: '响应体提前结束',
  response_read_timeout: '读取响应超时',
  response_too_large: '响应超过大小限制',
  unsupported_encoding: '不支持的响应编码',
  decode_response: '响应解压失败',
  unexpected_response_format: '响应格式不符',
  invalid_response: '响应数据无效',
  response_conversion: '响应转换失败',
  invalid_batch_response: '多图结果无效',
  invalid_embedding: '向量结果不匹配',
  dns_error: '域名解析失败',
  dns_timeout: '域名解析超时',
  connect_failed: '建立连接失败',
  connect_timeout: '建立连接超时',
  proxy_connect: '出站代理连接失败',
  tls_certificate: 'TLS 证书验证失败',
  tls_handshake: 'TLS 握手失败',
  tls_handshake_timeout: 'TLS 握手超时',
  upload_failed: '上传请求失败',
  upload_timeout: '上传请求超时',
  response_header_timeout: '上游响应头超时',
  request_timeout: '请求超时',
  connection_reset: '连接被重置',
  connection_closed: '连接提前关闭',
  send_failed: '上游请求发送失败',
  auth: '上游认证失败',
  quota: '上游额度不足',
  rate_limit: '上游限流',
  model_capacity: '模型暂时满载',
  model_unavailable: '模型不存在或不支持',
  content_policy: '上游内容策略拒绝',
  unsupported_client: '上游不支持此客户端',
  context_length_exceeded: '上下文超长',
  request_too_large: '请求体过大',
  invalid_request_error: '请求参数无效',
  request_rejected: '请求被拒绝',
  upstream_forbidden: '上游拒绝访问',
  upstream_not_found: '上游资源不存在',
  upstream_redirect: '上游返回重定向',
  upstream_request_timeout: '上游返回请求超时',
  upstream_internal_error: '上游内部错误',
  upstream_request_failed: '上游转发请求失败',
  upstream_bad_gateway: '上游网关错误',
  upstream_unavailable: '上游服务不可用',
  upstream_overloaded: '上游服务过载',
  upstream_gateway_timeout: '上游网关超时',
  client_cancelled: '客户端已中止',
  downstream_write: '写入客户端失败',
  cancelled: '请求已取消',
  channel_branch_capacity: '渠道分支队列已满',
  channel_branch_timeout: '渠道分支排队超时',
  queue_full: '上游共享队列已满',
  queue_timeout: '上游共享队列等待超时',
  queue_cooldown: '限流冷却超过排队时限',
  candidate_removed: '上游组合已移除',
  background_busy: '后台调用未获得名额',
  configuration_error: '渠道配置错误',
  build_request: '构建请求失败',
  route_validation: '路由校验失败',
  internal_call: '内部调用失败',
  request_body: '读取请求体失败',
  request_log: '准备请求日志失败',
  invalid_request: '请求无效',
  unsupported_protocol: '不支持的协议',
  content_safety: '内容安全检查未通过',
  content_safety_hook: '内容安全处理失败',
  vision_layer: '图片理解失败',
  image_compress: '图片压缩失败',
  local_response: '网关响应处理失败',
  missing_response: '网关未交付响应',
  process_interrupted: '网关处理被中断',
  local_admission: '本地准入失败',
  network: '网络请求失败',
  upstream: '上游请求异常',
  upstream_error: '上游服务异常',
  upstream_denied: '上游拒绝访问',
  upstream_4xx: '上游返回 4xx',
  upstream_5xx: '上游返回 5xx',
  credential_or_quota: '凭据或额度异常',
  read_body: '响应体读取失败',
  read_response: '响应读取失败',
  response_processing: '响应处理失败',
  embedding: '向量请求失败',
  timeout: '请求超时',
  client_error: '客户端配置错误',
  unavailable: '渠道不可用',
  local_error: '网关本地错误',
  unclassified: '未分类',
  content_policy_error: '上游内容策略拒绝',
  unknown_error: '未记录错误类型'
}

export function errorLabel(code?: string | null): string {
  if (!code) return ''
  return Object.prototype.hasOwnProperty.call(ERROR_LABELS, code) ? ERROR_LABELS[code] : code
}

export function errorDescription(code?: string | null): string {
  const label = errorLabel(code)
  return code && code !== label ? `${label} · ${code}` : label
}

export function errorOptions(codes: string[] = Object.keys(ERROR_LABELS)) {
  return codes.map(value => ({ title: errorDescription(value), value }))
}

export function availabilityReason(reason: string) {
  if (!reason) return '尚无有效结果'
  if (reason === 'success') return '最近有效结果成功'
  if (reason === 'model_not_found') return errorLabel('model_unavailable')
  if (reason === 'rate_limited') return errorLabel('rate_limit')
  return errorLabel(reason)
}
