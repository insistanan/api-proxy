package sensitive

import (
	"slices"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

// 本文件是误报 / 漏报回归语料：want 为期望被掩码的原文片段（按出现顺序）。
// 每个用例都记录一个"为什么"，改动规则时先看这里有没有被动到的取舍。

func newInfoRuleDetector(t *testing.T, rule, ipScope string) *InfoDetector {
	t.Helper()
	detector, err := NewInfoDetector(config.SensitiveInfoConfig{
		Enabled:      true,
		EnabledRules: []string{rule},
		IPMaskScope:  ipScope,
	})
	require.NoError(t, err, "创建检测器失败: %v", err)
	return detector
}

type detectionCase struct {
	name string
	text string
	want []string
}

func infoOriginals(detector *InfoDetector, text string) []string {
	var got []string
	for _, match := range detector.FindAll(text) {
		got = append(got, match.Original)
	}
	return got
}

func runInfoCases(t *testing.T, detector *InfoDetector, cases []detectionCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := infoOriginals(detector, tc.text); !slices.Equal(got, tc.want) {
				t.Fatalf("命中 = %q，期望 %q", got, tc.want)
			}
		})
	}
}

func TestPhoneDetectionRegression(t *testing.T) {
	runInfoCases(t, newInfoRuleDetector(t, config.SensitiveInfoRulePhone, ""), []detectionCase{
		{"中文上下文词", "我的手机号是13812345678，请联系", []string{"13812345678"}},
		{"英文上下文词", "phone: 13912345678", []string{"13912345678"}},
		{"国际区号前缀", "+86 13712345678", []string{"13712345678"}},
		{"上下文在号码之后", "13612345678 是我的电话", []string{"13612345678"}},

		{"无上下文的 11 位数字（订单号、时间戳）", "order id 13812345678 shipped", nil},
		{"毫秒时间戳", `{"ts":1380123456789}`, nil},
		{"12 位数字不是手机号", "phone 138123456789", nil},
		{"10 位数字不是手机号", "phone 1381234567", nil},
		{"非 13-19 号段", "phone 12812345678", nil},
		{"嵌在字母数字串里", "phone x13812345678", nil},
		{"上下文词太远", "手机" + repeatRune("，", 80) + "13812345678", nil},
		// 已知取舍：上下文词窗口内出现的任何 11 位 1[3-9] 数字都会被掩码，
		// 即使它其实是 ID。宁可多掩，不漏掉真实手机号。
		{"上下文词旁的非手机号 ID 仍被掩码（已知取舍）", "tel 15000000000", []string{"15000000000"}},
	})
}

func repeatRune(value string, count int) string {
	result := ""
	for range count {
		result += value
	}
	return result
}

func TestIPDetectionRegression(t *testing.T) {
	public := newInfoRuleDetector(t, config.SensitiveInfoRuleIPAddress, config.SensitiveInfoIPMaskScopePublic)
	runInfoCases(t, public, []detectionCase{
		{"公网地址", "connect to 8.8.8.8:53", []string{"8.8.8.8"}},
		{"公网地址紧邻中文", "服务器8.8.4.4无响应", []string{"8.8.4.4"}},
		{"文档网段 TEST-NET-3 视为非公网", "服务器203.0.113.9无响应", nil},
		{"句末公网地址", "ping 1.1.1.1.", []string{"1.1.1.1"}},

		{"私网 10/8", "gateway 10.0.0.1", nil},
		{"私网 192.168/16", "host 192.168.1.20", nil},
		{"私网 172.16/12", "host 172.16.5.5", nil},
		{"回环", "listen 127.0.0.1:8080", nil},
		{"未指定地址", "bind 0.0.0.0", nil},
		{"链路本地", "169.254.169.254", nil},
		{"版本号语境", "Chrome version 120.0.6099.109", nil},
		{"release 语境", "release 1.2.3.4", nil},
		{"构建号语境", "build=118.0.5993.70", nil},
		{"超范围八位组", "999.999.999.999", nil},
		{"嵌在标识符里", "v8.8.8.8x", nil},
		{"紧跟字母", "8.8.8.8a", nil},
		{"紧随其前的字母", "a8.8.8.8", nil},
		{"五段点分数字不是 IP", "1.2.3.4.5", nil},
		{"五段点分数字的后四段也不是 IP", "v 9.8.8.8.8", nil},
		{"句末点号不影响 IP", "server 8.8.4.4.", []string{"8.8.4.4"}},
		// 已知取舍：版本词必须紧邻（32 字节窗口内、中间只有分隔符）才免除，
		// 版本词与地址之间隔着其它文字时，公网形态的地址仍会被掩码。
		{"版本词与地址被其它文字隔开仍被掩码（已知取舍）", "version info follows: 8.8.4.4", []string{"8.8.4.4"}},
	})

	all := newInfoRuleDetector(t, config.SensitiveInfoRuleIPAddress, config.SensitiveInfoIPMaskScopeAll)
	runInfoCases(t, all, []detectionCase{
		{"all 范围掩码私网", "gateway 10.0.0.1 and 192.168.1.20", []string{"10.0.0.1", "192.168.1.20"}},
		{"all 范围掩码回环", "127.0.0.1", []string{"127.0.0.1"}},
		{"all 范围仍排除版本号语境", "version 10.0.0.1", nil},
	})
}

func newCredentialRuleDetector(t *testing.T, rule string) *CredentialDetector {
	t.Helper()
	detector, err := NewCredentialDetector(config.CredentialConfig{
		Enabled:      true,
		EnabledRules: []string{rule},
	})
	require.NoError(t, err, "创建凭据检测器失败: %v", err)
	return detector
}

func runCredentialCases(t *testing.T, detector *CredentialDetector, cases []detectionCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, match := range detector.FindAll(tc.text) {
				got = append(got, match.Original)
			}
			require.Falsef(t, !slices.Equal(got, tc.want), "命中 = %q，期望 %q", got, tc.want)
		})
	}
}

func TestNamedSecretRegression(t *testing.T) {
	runCredentialCases(t, newCredentialRuleDetector(t, config.CredentialRuleNamedSecret), []detectionCase{
		{"环境变量赋值（带数字的值）", "export API_KEY=ZM9VYMFY1234bazqux12", []string{"ZM9VYMFY1234bazqux12"}},
		{"JSON 字段", `{"password": "hunter2hunter2"}`, []string{"hunter2hunter2"}},
		{"YAML 风格", "client_secret: s3cr3t-Value99", []string{"s3cr3t-Value99"}},
		{"带引号的混合大小写值", `API_KEY="Zm9vYmFyYmF6cXV4MTIz"`, []string{"Zm9vYmFyYmF6cXV4MTIz"}},
		{"大小写无关", "PASSWORD = 'Sup3rS3cret!'", []string{"Sup3rS3cret!"}},
		{"连续两行各自命中", "token=abcdef123456\npassword=zyxwvu654321", []string{"abcdef123456", "zyxwvu654321"}},

		// 未加引号、只含字母数字、出现"小写后接大写"或下划线、且不含数字的值视为代码
		// 标识符（如 password=passwordInput），不被 named_secret 掩码；含数字的值视为可能的凭据。
		{"未加引号的混合大小写且含数字的值", "export API_KEY=Zm9vYmFyYmF6cXV4MTIz", []string{"Zm9vYmFyYmF6cXV4MTIz"}},
		{"未加引号的纯驼峰标识符仍视为代码", "token=userNameValue", nil},
		{"未加引号且含下划线、含数字的值", "client_secret: s3cr3t_Value99", []string{"s3cr3t_Value99"}},
		{"未加引号且含下划线、不含数字的标识符仍视为代码", "client_secret: secret_value_name", nil},
		// 弱名称后接类型名（TS/Go/OpenAPI 的类型声明或示例值）不是凭据。
		{"类型声明里的 string", "secret: string", nil},
		{"类型声明里的 boolean", "token: boolean", nil},
		{"带引号的 OpenAPI 示例值", `"password": "string"`, nil},
		{"类型名前缀的真实值仍命中", "password=stringvalue99", []string{"stringvalue99"}},
		// 值与键名相同是代码里的同名传参（Go 结构体字面量、对象简写展开）。
		{"Go 字面量同名传参", "detector: detector, credential: credential}", nil},
		{"同名传参忽略大小写与分隔符", "api_key: apiKey", nil},
		{"值只是以键名开头的真实密码仍命中", "password=password123", []string{"password123"}},

		{"占位符", "password=your_password_here", nil},
		{"过短的值", "password=abc", nil},
		{"引用环境变量而非字面值", "password=${DB_PASSWORD}", nil},
		{"函数调用", "token=getToken()", nil},
		{"URL 值", "token=https://example.com/callback", nil},
		{"路径值", "secret=/run/secrets/db", nil},
		{"名称只是前缀的一部分", "my_passwordless=abcdefghij", nil},
		{"名称后缀拼接", "passwords=abcdefghij", nil},
		{"散文里的 token 一词", "the token is used for auth: see docs", nil},
	})
}

func TestHighEntropyRegression(t *testing.T) {
	const secret = "q8Zk3Lm9Xp2Rt7Vb5Nc1Wd4Yh6Jg0AsFe"
	runCredentialCases(t, newCredentialRuleDetector(t, config.CredentialRuleHighEntropy), []detectionCase{
		{"带秘密语义名称的高熵值", "encryption_key=" + secret, []string{secret}},
		{"JSON 里的 signingKey", `{"signingKey": "` + secret + `"}`, []string{secret}},

		{"名称不含秘密语义", "commit_hash=" + secret, nil},
		{"值过短", "encryption_key=q8Zk3Lm9Xp2Rt7", nil},
		{"低熵重复值", "encryption_key=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil},
	})
}

func TestKnownAPIKeyRegression(t *testing.T) {
	const anthropic = "sk-ant-api03-abcdefghijklmnopqrstuvwx"
	runCredentialCases(t, newCredentialRuleDetector(t, config.CredentialRuleAPIKey), []detectionCase{
		{"Anthropic 密钥", "key " + anthropic + " end", []string{anthropic}},
		{"GitHub 令牌", "ghp_abcdefghijklmnopqrstuvwxyz0123456789", []string{"ghp_abcdefghijklmnopqrstuvwxyz0123456789"}},
		{"AWS 访问密钥 ID", "AKIAABCDEFGHIJKLMNOP", []string{"AKIAABCDEFGHIJKLMNOP"}},
		{"Bearer 令牌只掩码令牌本体", "Authorization: Bearer abcdefghijklmnop1234", []string{"abcdefghijklmnop1234"}},

		{"sk- 后过短", "sk-short", nil},
		{"Bearer 后过短", "Bearer abc", nil},
		// sk- 必须在词边界上：task-/risk-/desk- 这类连字符 slug 的后缀不是密钥。
		{"slug 里的 sk- 不是密钥", "task-list-item-number-one-two-three", nil},
		{"risk- 开头的长 slug", "risk-assessment-for-production-deployments", nil},
		{"引号后的 sk- 仍命中", `"sk-abcdefghijklmnopqrstuvwxyz"`, []string{"sk-abcdefghijklmnopqrstuvwxyz"}},
		{"等号后的 sk- 仍命中", "OPENAI=sk-abcdefghijklmnopqrstuvwxyz", []string{"sk-abcdefghijklmnopqrstuvwxyz"}},
	})
}

func TestVendorCredentialRulesRegression(t *testing.T) {
	// 以下均为运行期拼接的合成测试凭据（避免字面量触发源码秘密扫描），
	// 仅用于验证规则捕获边界、熵阈值与代码/日志语境防误报。
	join := func(parts ...string) string {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p)
		}
		return b.String()
	}
	var (
		gitlabPAT  = join("glpat", "-", "A9xK2mQp7L", "z4Wv8Nr3Ty")
		slackBot   = join("xoxb", "-", "12345678901", "-", "234567890123", "-", "AbCdEfGhIjKl", "MnOpQrStUvWx")
		stripeLive = join("sk_live", "_", "51Nx9Qp2Km7W", "z4Lv8Rt3Yb6Hj")
		npmToken   = join("npm", "_", "A9xK2mQp7Lz4", "Wv8Nr3Ty5Bc6", "Df7Eg8Hi9Jk0")
		hfToken    = join("hf", "_", "AbCdEfGhIjKl", "MnOpQrStUvWx", "YzAbCdEfGh")
		aliAK      = join("LTAI", "5t9xK2mQp7", "Lz4Wv8Nr3T")
		doPAT      = join("dop_v1", "_", "0123456789abcdef", "0123456789abcdef", "0123456789abcdef", "0123456789abcdef")
		linearKey  = join("lin_api", "_", "A9xK2mQp7Lz4", "Wv8Nr3Ty5Bc6", "Df7Eg8Hi9Jk0", "Lm1N")
		ageKey     = join("AGE-SECRET-KEY-", "1QPZRY9X8GF2TV", "DW0S3JN54KHCE6", "MUA7LQPZRY9X8G", "F2TVDW0S3JN54KHCE")
	)
	runCredentialCases(t, newCredentialRuleDetector(t, config.CredentialRuleAPIKey), []detectionCase{
		{"GitLab PAT 不吞掉引号与分号", `export GITLAB="` + gitlabPAT + `";`, []string{gitlabPAT}},
		{"Slack Bot 令牌", "notify via " + slackBot + " in channel", []string{slackBot}},
		{"Stripe Secret Key", `{"stripe": "` + stripeLive + `"}`, []string{stripeLive}},
		{"npm Access Token", "//registry.npmjs.org/:_authToken=" + npmToken, []string{npmToken}},
		{"Hugging Face Token", "HF=" + hfToken, []string{hfToken}},
		{"Alibaba Cloud AccessKey ID", "ak=" + aliAK, []string{aliAK}},
		{"DigitalOcean PAT", "token " + doPAT, []string{doPAT}},
		{"Linear API Key", "LINEAR=" + linearKey, []string{linearKey}},
		{"Age Secret Key", "key: " + ageKey, []string{ageKey}},

		// 负例：代码、配置、日志、聊天文本不应误报
		{"代码里的 npm_ 前缀短变量名", "const npm_config_cache = '/tmp/npm';", nil},
		{"代码里的 hf_ 前缀短函数名", "def hf_download_model(name): return name", nil},
		{"日志中的普通 URL 与 commit SHA", "deployed sourcegraph commit 0123456789abcdef0123456789abcdef01234567 on cloudflare edge", nil},
		{"普通聊天与配置文本", "请帮我检查 slack 和 gitlab 的 webhook 配置，版本号 v1.0-rc1，无真实密钥", nil},
		{"低熵占位值被熵阈值过滤", "glpat-aaaaaaaaaaaaaaaaaaaa", nil},
	})
}

func TestUsageFieldsKeepContentInspection(t *testing.T) {
	d := newCredentialRuleDetector(t, config.CredentialRuleNamedSecret)
	for _, field := range []string{
		"max_tokens", "inputTokens", "total_token_count", "tokenizer", "original_token_count",
		"cachedPromptTokenCount", "usage.output_tokens_details", "tokens-per-second", "token_budget",
		"time_to_first_token", "costPerToken", "token_type", "tokenizer_config",
	} {
		require.Empty(t, d.FindField(field, "4096"), field)
		hits := d.FindField(field, "password=fixture-12345")
		require.Len(t, hits, 1, field)
		require.Equal(t, "fixture-12345", hits[0].Original, field)
	}
	for _, field := range []string{
		"token", "access_token", "refreshToken", "client-token", "auth.token", "tokenValue",
		"access_tokens", "developerToken", "DEVELOPER_TOKEN", "github_token_2",
	} {
		require.NotEmpty(t, d.FindField(field, "fixture-12345"), field)
	}
}

func TestPhoneBeforeGroupedNumber(t *testing.T) {
	d := newInfoRuleDetector(t, config.SensitiveInfoRulePhone, "")
	require.Equal(t, []string{"13812345678"}, infoOriginals(d, "手机 13812345678 123"))
}
