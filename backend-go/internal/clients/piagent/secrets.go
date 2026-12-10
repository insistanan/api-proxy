package piagent

import (
	"strings"
)

// MaskSecret 脱敏密钥字符串。
// 长度 <= 8 时只显示"已配置"；长度 > 8 时保留前 4 后 4 字符，中间用 ... 代替。
// 环境引用 {env:VAR} 格式保持不变。
func MaskSecret(secret string) string {
	if secret == "" {
		return ""
	}
	if strings.HasPrefix(secret, "{env:") && strings.HasSuffix(secret, "}") {
		return secret
	}
	if len(secret) <= 8 {
		return "已配置"
	}
	return secret[:4] + "..." + secret[len(secret)-4:]
}
