package clients

import (
	"context"
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/infra/upstreamreq"
)

const antigravityPromptOrigin = "https://phistory.cc"

// 只提取身份段；归档中的工具定义、示例对话与 CLI 专属工作流不属于代理身份。
func FetchAntigravityIdentityUsing(ctx context.Context, version string, get func(context.Context, string) ([]byte, int, error)) (string, string, error) {
	if version == "" {
		return "", "", fmt.Errorf("Antigravity 提示词版本不能为空")
	}
	if err := upstreamreq.ValidateDisguiseVersion(version); err != nil {
		return "", "", err
	}
	source := antigravityPromptOrigin + "/captures/antigravity/" + version + "/variants/default/prompt.md"
	body, status, err := get(ctx, source)
	if err != nil {
		return "", source, fmt.Errorf("获取 Antigravity %s 身份提示词失败: %w", version, err)
	}
	if status != 200 {
		return "", source, fmt.Errorf("获取 Antigravity %s 身份提示词失败: HTTP %d", version, status)
	}
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	start := strings.Index(text, "<identity>")
	end := strings.Index(text, "</identity>")
	if start < 0 || end < start || strings.Count(text, "<identity>") != 1 || strings.Count(text, "</identity>") != 1 {
		return "", source, fmt.Errorf("Antigravity %s 归档缺少唯一的 identity 段", version)
	}
	identity := text[start : end+len("</identity>")]
	if err := upstreamreq.ValidateAntigravityIdentity(identity); err != nil {
		return "", source, err
	}
	return identity, source, nil
}
