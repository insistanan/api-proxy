package sensitive

import (
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var gateTokens = []string{
	"sk-", "sk-ant-", "sk-proj-", "sk-svcacct-", "SK-", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "GHP_", "ghx_",
	"github_pat_", "GITHUB_PAT_", "xai-", "XAI-", "AIza", "aiza", "AKIA", "akia", "ASIA", "asia", "eyJ", "EYJ", "eyj",
	"Bearer ", "bearer\t", "BEARER  ", "Bearer", "bearerx",
	"password", "Password", "PASSWD", "passwd", "secret", "SECRET", "token", "Token", "credential", "api_key", "api-key",
	"apikey", "API_KEY", "access_key", "access-token", "private_key", "private-key", "client_secret", "aws_secret_access_key",
	"encryption_key", "signingKey", "my_token", "tokenValue", "pass_word", "to.ken", "key",
	"dsn", "DSN", "database_url", "DATABASE_URL", "connection_string", "Connection-String",
	"postgres://", "https://", "redis://", "://", "http://user:pw@", "mongodb+srv://u:p@h", "@", ":", "=", ": ", " = ", " :", "=\"", ":'",
	"\"", "'", "\n", "\t", "\r\n", " ", "  ", ",", "{", ";", "}", "/", ".", "-", "_", "+", "~",
	"ſ", "K", "high", "Asia", "right", "night",
	"-----BEGIN PRIVATE KEY-----", "-----END PRIVATE KEY-----",
}

const gateAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/=_-."

func randomGateText(random *rand.Rand) string {
	var builder strings.Builder
	for count := random.Intn(24) + 1; count > 0; count-- {
		if random.Intn(3) == 0 {
			for length := random.Intn(45); length > 0; length-- {
				builder.WriteByte(gateAlphabet[random.Intn(len(gateAlphabet))])
			}
			continue
		}
		builder.WriteString(gateTokens[random.Intn(len(gateTokens))])
	}
	return builder.String()
}

// gate 必须是必要条件：gate 返回 false 时，规则不得有任何命中。
func assertGateIsNecessary(t *testing.T, text string) {
	t.Helper()
	for _, rule := range allCredentialRules() {
		if rule.gate == nil || rule.gate(text) {
			continue
		}
		if found := rule.find(text); len(found) > 0 {
			t.Fatalf("规则 %s 的 gate 拦截了有命中的文本: %q 命中 %q", rule.name, text, text[found[0].start:found[0].end])
		}
	}
}

func TestCredentialGatesAreNecessaryConditionsOnRandomText(t *testing.T) {
	random := rand.New(rand.NewSource(20260101))
	iterations := 300000
	if testing.Short() {
		iterations = 30000
	}
	for iteration := 0; iteration < iterations; iteration++ {
		assertGateIsNecessary(t, randomGateText(random))
	}
}

func TestCredentialGatesAreNecessaryConditionsOnRepositoryText(t *testing.T) {
	forEachRepositoryText(t, func(text string) {
		assertGateIsNecessary(t, text)
	})
}

// forEachRepositoryText 遍历仓库内的源码与文档文本，作为真实语料；语料不足时跳过。
func forEachRepositoryText(t *testing.T, visit func(text string)) {
	t.Helper()
	if testing.Short() {
		t.Skip("慢测试：遍历整个仓库语料，-short 下跳过，全量回归执行")
	}
	root := filepath.Join("..", "..", "..", "..")
	files := 0
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "dist", ".config", ".ccb_config", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".go", ".md", ".ts", ".vue", ".json", ".mjs", ".yml", ".yaml":
		default:
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil || len(data) > 2<<20 {
			return nil
		}
		files++
		text := string(data)
		visit(text)
		for start := 0; start < len(text); start += 1500 {
			visit(text[start:min(start+2000, len(text))])
		}
		return nil
	})
	if files < 50 {
		t.Skipf("仓库语料不足: %d 个文件", files)
	}
}

func TestCredentialGatesRejectOrdinaryText(t *testing.T) {
	prose := "The night is bright and right. Asia is large; the highest peak is in the high north. Key idea: keep it simple."
	for _, rule := range allCredentialRules() {
		require.Falsef(t, rule.gate != nil && rule.gate(prose), "规则 %s 的 gate 不应放行普通英文: %q", rule.name, prose)
	}
}

func TestCredentialGatesPassRealisticSecrets(t *testing.T) {
	cases := map[string]string{
		"api_key":           "key: sk-proj-abcdefghijklmnopqrstuvwxyz0123456789",
		"named_secret":      `{"password": "hunter2hunter2"}`,
		"connection_string": "DATABASE_URL=postgres://user:secretpw@db.example.com:5432/app",
		"high_entropy":      "client_token = Zx9Qw7Er5Ty3Ui1Op0As8Df6Gh4Jk2Lm+/=",
	}
	for name, text := range cases {
		var matched bool
		for _, rule := range allCredentialRules() {
			if rule.name != name {
				continue
			}
			matched = true
			require.False(t, rule.gate != nil && !rule.gate(text), "规则 %s 的 gate 不应拦截真实秘密: %q", name, text)
			require.False(t, len(rule.find(text)) == 0, "规则 %s 应命中: %q", name, text)
		}
		require.True(t, matched, "未找到规则 %s", name)
	}
}
