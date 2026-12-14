package config

import "strings"

func validateChannelInferenceModes(kind string, up *UpstreamConfig) error {
	for _, field := range []struct {
		name, protocol string
		mode           *string
	}{
		{"GPT Fast", "responses", &up.GPTFastMode},
		{"GPT Persistent", "responses", &up.PersistentMode},
		{"Claude Fast", "claude", &up.ClaudeFastMode},
	} {
		*field.mode = strings.TrimSpace(*field.mode)
		switch *field.mode {
		case "", "inherit":
			continue
		case "on", "off":
			if !IsConversationChannelKind(kind) || up.ServiceType != field.protocol {
				return proxyConfigErrorf("%s 仅适用于 %s 对话上游", field.name, field.protocol)
			}
		default:
			return proxyConfigErrorf("无效的 %s 模式 %q", field.name, *field.mode)
		}
	}
	return nil
}
