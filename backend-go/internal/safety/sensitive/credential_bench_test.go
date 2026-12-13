package sensitive

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
)

const benchCorpusBytes = 700 << 10

// benchCodeCorpus 取仓库 internal 下的 Go 源码，是 Agent 请求里最常见的文本形态之一。
func benchCodeCorpus(b *testing.B) string {
	b.Helper()
	var builder strings.Builder
	_ = filepath.WalkDir(filepath.Join("..", ".."), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || builder.Len() >= benchCorpusBytes {
			return filepath.SkipAll
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if data, readErr := os.ReadFile(path); readErr == nil {
			builder.Write(data)
		}
		return nil
	})
	if builder.Len() < benchCorpusBytes/2 {
		b.Skip("缺少 Go 源码语料")
	}
	return builder.String()
}

// benchProseCorpus 取英文 README 重复铺满，代表不含赋值结构的自然语言文本。
func benchProseCorpus(b *testing.B) string {
	b.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "README-en.md"))
	if err != nil {
		b.Skip("缺少英文散文语料")
	}
	return strings.Repeat(string(data), benchCorpusBytes/len(data)+1)
}

func defaultCredentialConfigForBench() config.CredentialConfig {
	return config.CredentialConfig{
		Enabled: true,
		EnabledRules: []string{
			config.CredentialRuleAPIKey, config.CredentialRuleNamedSecret, config.CredentialRulePrivateKey,
			config.CredentialRuleConnectionString, config.CredentialRuleHighEntropy,
		},
	}
}

func BenchmarkCredentialFindField(b *testing.B) {
	detector, err := NewCredentialDetector(defaultCredentialConfigForBench())
	if err != nil {
		b.Fatal(err)
	}
	for _, field := range []string{"original_token_count", "inputTokens", "access_token"} {
		b.Run(field, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				detector.FindField(field, "4096")
			}
		})
	}
}

func BenchmarkCredentialFindAll(b *testing.B) {
	detector, err := NewCredentialDetector(defaultCredentialConfigForBench())
	if err != nil {
		b.Fatal(err)
	}
	for name, text := range map[string]string{"code": benchCodeCorpus(b), "prose": benchProseCorpus(b)} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			for b.Loop() {
				detector.FindAll(text)
			}
		})
	}
}

func BenchmarkCredentialRules(b *testing.B) {
	for name, text := range map[string]string{"code": benchCodeCorpus(b), "prose": benchProseCorpus(b)} {
		for _, rule := range allCredentialRules() {
			b.Run(name+"/"+rule.name, func(b *testing.B) {
				b.SetBytes(int64(len(text)))
				b.ReportAllocs()
				for b.Loop() {
					if rule.gate == nil || rule.gate(text) {
						rule.find(text)
					}
				}
			})
		}
	}
}
