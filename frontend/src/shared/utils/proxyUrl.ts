const proxyProtocols = new Set(['http:', 'https:', 'socks5:', 'socks5h:'])

export function validateProxyUrl(value: string, requiredMessage = '请输入代理地址'): true | string {
  const raw = value?.trim()
  if (!raw) return requiredMessage

  let parsed: URL
  try {
    parsed = new URL(raw)
  } catch {
    return '请输入有效的代理地址'
  }
  if (!proxyProtocols.has(parsed.protocol)) return '仅支持 http、https、socks5 和 socks5h 协议'
  if (!parsed.hostname) return '代理地址必须包含主机'
  if ((parsed.pathname && parsed.pathname !== '/') || parsed.search || parsed.hash) {
    return '代理地址不能包含路径、查询参数或片段'
  }
  return true
}
