package upstreamreq

import (
	"fmt"
	"strings"
)

type AntigravityPromptStatus struct {
	Version string `json:"version"`
	Source  string `json:"source"`
}

type antigravityPromptSnapshot struct {
	AntigravityPromptStatus
	text string
}

func ValidateAntigravityIdentity(identity string) error {
	// 官方身份段会引用请求分隔标签；允许这些字面标签，但不接纳其它嵌套区块。
	content := strings.ReplaceAll(strings.ReplaceAll(identity, "<USER_REQUEST>", ""), "</USER_REQUEST>", "")
	if len(identity) > 16<<10 || !strings.HasPrefix(identity, "<identity>\nYou are Antigravity,") ||
		!strings.HasSuffix(identity, "</identity>") || !strings.Contains(identity, "Google Deepmind") ||
		strings.Contains(strings.TrimSuffix(strings.TrimPrefix(content, "<identity>"), "</identity>"), "<") {
		return fmt.Errorf("Antigravity 身份段格式无效，保留现有提示词")
	}
	return nil
}

func SetAntigravityIdentity(version, source, identity string) error {
	return defaultDisguiseStore.SetAntigravityIdentity(version, source, identity)
}

func AntigravityIdentityStatus() AntigravityPromptStatus {
	return CurrentDisguiseSnapshot().AntigravityIdentityStatus()
}
