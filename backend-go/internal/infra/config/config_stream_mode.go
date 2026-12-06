package config

import "strings"

// ResolveStreamMode 不修改客户端请求，只选择本次上游的传输方式。
func (u *UpstreamConfig) ResolveStreamMode(requested bool) bool {
	if u == nil {
		return requested
	}
	switch u.StreamMode {
	case "stream":
		return true
	case "non_stream":
		return false
	default:
		return requested
	}
}

func validateChannelStreamMode(kind string, upstream *UpstreamConfig) error {
	upstream.StreamMode = strings.TrimSpace(upstream.StreamMode)
	switch upstream.StreamMode {
	case "", "inherit":
		return nil
	case "stream", "non_stream":
		if kind == "messages" || kind == "responses" || kind == "chat" || kind == "gemini" {
			return nil
		}
		return proxyConfigErrorf("%s 渠道不支持对话流式模式", kind)
	default:
		return proxyConfigErrorf("无效的上游响应方式 %q", upstream.StreamMode)
	}
}
