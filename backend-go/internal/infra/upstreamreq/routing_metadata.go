package upstreamreq

// StripRoutingMetadata 移除网关选渠字段，保留客户端 metadata；返回正文是否变化。
func StripRoutingMetadata(payload map[string]interface{}) bool {
	metadata, ok := payload["metadata"].(map[string]interface{})
	if !ok {
		return false
	}
	changed := false
	for _, field := range []string{"channel_index", "purpose"} {
		if _, exists := metadata[field]; exists {
			delete(metadata, field)
			changed = true
		}
	}
	if changed && len(metadata) == 0 {
		delete(payload, "metadata")
	}
	return changed
}
