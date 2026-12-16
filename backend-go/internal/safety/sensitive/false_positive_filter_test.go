package sensitive

import (
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func TestCodingAgentFalsePositiveFilter_InfoIDRuns(t *testing.T) {
	phone := newInfoRuleDetector(t, config.SensitiveInfoRulePhone, "")
	runInfoCases(t, phone, []detectionCase{
		{"UUID 内嵌 11 位数字不误报手机号", "phone uuid=550e8400-1381-2345-6789-446655440000", nil},
		{"Git SHA 内嵌 11 位数字不误报手机号", "phone commit=a1b2c3d4138123456789abcdef0123456789abcd", nil},
		{"短十六进制摘要内嵌不误报手机号", "phone digest=a1b2138123456789cd", nil},
		{"元素令牌不误报手机号", "phone s12345678:13812345678", nil},
		{"真实手机号与 UUID 并存仍命中手机号", "phone=13812345678 trace=550e8400-1381-2345-6789-446655440000", []string{"13812345678"}},
	})
}

func TestCodingAgentFalsePositiveFilter_Credentials(t *testing.T) {
	named := newCredentialRuleDetector(t, config.CredentialRuleNamedSecret)
	runCredentialCases(t, named, []detectionCase{
		{"Go 短变量声明不误报", "token :=varName123", nil},
		{"源码文件名加行号不误报", "secret.go:123456", nil},
		{"绝对源码路径不误报", "token=/Users/dev/project/auth.go", nil},
		{"家目录路径不误报", "private_key=~/keys/id_rsa", nil},
		{"Windows 路径不误报", `secret=C:\secrets\dev.key`, nil},
		{"语义版本号不误报", "token=v1.2.3-rc1", nil},
		{"RFC3339 时间戳不误报", "token=2026-04-01T12:34:56Z", nil},
		{"技能名不误报", "claude-code:my-skill-name", nil},
		{"紧凑冒号含数字密钥不被技能名规则误杀", "api-key:s3cr3t-9988", []string{"s3cr3t-9988"}},
		{"空环境变量后紧跟真实凭据仅命中后项", "UI_PASSWORD= UI_TOKEN=RealSecret99", []string{"RealSecret99"}},
		{"含数字的真实密码不被标识符规则误杀", "password=myPassword123", []string{"myPassword123"}},
		{"下划线含数字的真实密码仍命中", "password=app_secret_99", []string{"app_secret_99"}},
		{"URL 查询串中真实 API Key 仅脱敏值部分", "fetch https://api.example.com/v1/data?api_key=ZM9VYMFY1234bazqux12&page=2", []string{"ZM9VYMFY1234bazqux12"}},
		{"URL 句末标点不被吞入查询串密钥", "check https://api.example.com/v1/data?x-goog-api-key=ZM9VYMFY1234bazqux12.", []string{"ZM9VYMFY1234bazqux12"}},
		{"URL 查询串分页令牌不误报", "fetch https://api.example.com/v1/list?page_token=CgUIAhAB123456", nil},
		{"URL 查询串占位符不误报", "fetch https://api.example.com/v1/auth?api_key=your_api_key_here", nil},
		{"URL 查询串 UUID 不误报", "fetch https://api.example.com/v1/auth?api_key=550e8400-e29b-41d4-a716-446655440000", nil},
	})

	highEntropy := newCredentialRuleDetector(t, config.CredentialRuleHighEntropy)
	const secret = "q8Zk3Lm9Xp2Rt7Vb5Nc1Wd4Yh6Jg0AsFe"
	runCredentialCases(t, highEntropy, []detectionCase{
		{"分页令牌字段不误报", "next_page_token=" + secret, nil},
		{"CSRF 令牌字段不误报", "csrf_token=" + secret, nil},
		{"过期时间字段不误报", "token_expires_at=" + secret, nil},
		{"路径字段不误报", "private_key_path=" + secret, nil},
		{"请求头名称字段不误报", "api_key_header=" + secret, nil},
		{"元素令牌字段不误报", "element_token=" + secret, nil},
		{"技能名长 slug 不误报高熵", "token-plugin:review-pull-request-and-summarize", nil},
		{"缓存密码字段保留高熵检测", "redis_cache_password=" + secret, []string{secret}},
		{"文件加密密钥字段保留高熵检测", "file_encryption_key=" + secret, []string{secret}},
		{"对象存储密钥字段保留高熵检测", "object_storage_secret=" + secret, []string{secret}},
	})
}

func TestCodingAgentFalsePositiveFilter_StructuredFields(t *testing.T) {
	named := newCredentialRuleDetector(t, config.CredentialRuleNamedSecret)

	// 结构化 JSON 中明显的非秘密值（时间戳、路径、版本号、UUID、代码标识符）不应整段误杀。
	for _, value := range []string{
		"2026-04-01T12:00:00Z",
		"v2.14.0-rc1",
		"/Users/dev/project/secrets.yaml",
		"550e8400-e29b-41d4-a716-446655440000",
		"userApiKey",
		"OPENAI_API_KEY",
		"cfg.clientSecret",
		"https://example.com/oauth/token",
	} {
		require.Empty(t, named.FindField("api_key", value), "value=%q 不应被 FindField 误判", value)
	}

	// 非凭据元数据字段名同样不整段触发。
	for _, field := range []string{"page_token", "nextPageToken", "csrf_token", "private_key_path", "token_expires_at", "api_key_header"} {
		require.Empty(t, named.FindField(field, "opaque-value-123456"), "field=%q 不应触发凭据字段整段覆盖", field)
	}

	// 真实凭据字段与真实秘密值必须继续命中。
	hits := named.FindField("redis_cache_password", "s3cr3tPass99")
	require.Len(t, hits, 1)
	require.Equal(t, "s3cr3tPass99", hits[0].Original)

	hits = named.FindField("api_key", "myPassword123")
	require.Len(t, hits, 1)
	require.Equal(t, "myPassword123", hits[0].Original)
}
