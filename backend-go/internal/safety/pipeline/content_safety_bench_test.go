package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// 端到端基准衡量请求前内容安全对请求延迟的附加开销：
// 解码 → 提取片段 → 检测 → 掩码 → 重新序列化，与 hook.Run 的真实路径一致。

func benchSafetySettings() config.ContentSafetyConfig {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.SensitiveInfo.Enabled = true
	settings.SensitiveInfo.Mode = config.ContentSafetyModeMask
	settings.SensitiveInfo.EnabledRules = []string{
		config.SensitiveInfoRulePhone, config.SensitiveInfoRuleIDCard, config.SensitiveInfoRuleEmail,
		config.SensitiveInfoRuleIPAddress, config.SensitiveInfoRuleBankCard,
	}
	settings.Credential.Enabled = true
	settings.Credential.EnabledRules = []string{
		config.CredentialRuleAPIKey, config.CredentialRuleNamedSecret, config.CredentialRulePrivateKey,
		config.CredentialRuleConnectionString, config.CredentialRuleHighEntropy,
	}
	return settings
}

func benchSnapshot(b *testing.B) *contentSafetySnapshot {
	b.Helper()
	settings := benchSafetySettings()
	info, err := sensitive.NewInfoDetector(settings.SensitiveInfo)
	if err != nil {
		b.Fatal(err)
	}
	credential, err := sensitive.NewCredentialDetector(settings.Credential)
	if err != nil {
		b.Fatal(err)
	}
	words, err := sensitive.NewWordFilter(settings.SensitiveWord)
	if err != nil {
		b.Fatal(err)
	}
	return &contentSafetySnapshot{settings: settings, allow: buildAllowlistIndex(settings), words: words, info: info, credential: credential}
}

// benchAgentBody 构造多轮 Agent 会话：每轮 user 提问 + assistant 回复 + 一块源码 tool_result。
func benchAgentBody(b *testing.B, turns int) []byte {
	b.Helper()
	var sources []string
	_ = filepath.WalkDir(filepath.Join("..", ".."), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || len(sources) >= turns {
			return filepath.SkipAll
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if data, readErr := os.ReadFile(path); readErr == nil && len(data) > 4096 {
			sources = append(sources, string(data[:min(len(data), 24<<10)]))
		}
		return nil
	})
	if len(sources) < turns {
		b.Skip("缺少 Go 源码语料")
	}
	messages := make([]map[string]any, 0, turns*3)
	for turn := 0; turn < turns; turn++ {
		messages = append(messages,
			map[string]any{"role": "user", "content": "请阅读下面这个文件并说明它做了什么，注意并发安全。第 " + string(rune('A'+turn%26)) + " 轮。"},
			map[string]any{"role": "assistant", "content": []map[string]any{{"type": "tool_use", "id": "tu", "name": "read", "input": map[string]any{"path": "x.go"}}}},
			map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "tu", "content": sources[turn]}}},
		)
	}
	body, err := json.Marshal(map[string]any{"model": "claude", "messages": messages})
	if err != nil {
		b.Fatal(err)
	}
	return body
}

func benchRunPreRequest(b *testing.B, hook *contentSafetyPreRequestHook, snapshot *contentSafetySnapshot, body []byte) {
	b.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://upstream.invalid/v1/messages", bytes.NewReader(body))
	if err != nil {
		b.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	ctx := context.Background()
	metadata := HookContext{APIType: "messages", PayloadProtocol: "messages", preRequestSnapshot: snapshot}
	metadata.redactionVault = sensitive.NewVaultWithContext(ctx)
	if _, err := hook.Run(ctx, metadata, HookResult{RequestBody: body, UpstreamRequest: req}); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkPreRequestSafetyCold(b *testing.B) {
	hook := &contentSafetyPreRequestHook{cfgManager: &config.ConfigManager{}}
	body := benchAgentBody(b, 30)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		snapshot := benchSnapshot(b)
		b.StartTimer()
		benchRunPreRequest(b, hook, snapshot, body)
	}
}

// 热路径：同一会话的下一轮，历史片段命中摘要缓存。
func BenchmarkPreRequestSafetyWarm(b *testing.B) {
	hook := &contentSafetyPreRequestHook{cfgManager: &config.ConfigManager{}}
	body := benchAgentBody(b, 30)
	snapshot := benchSnapshot(b)
	benchRunPreRequest(b, hook, snapshot, body)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		benchRunPreRequest(b, hook, snapshot, body)
	}
}

// 基线：不含任何检测，只做解码 / 提取 / 序列化，用来分离"检测本身"的成本。
func BenchmarkPreRequestSafetyBaselineNoDetect(b *testing.B) {
	body := benchAgentBody(b, 30)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		var payload map[string]any
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if err := decoder.Decode(&payload); err != nil {
			b.Fatal(err)
		}
		if _, err := extractSafetySegments("messages", payload); err != nil {
			b.Fatal(err)
		}
		if _, err := json.Marshal(payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSafetySSE(b *testing.B) {
	c := &RequestBinding{Ctx: b.Context()}
	v := sensitive.NewVault()
	const original = "fixture-value"
	if _, err := v.Mask(original, []sensitive.RedactionMatch{{Type: "CUSTOM", Original: original, End: len(original)}}); err != nil {
		b.Fatal(err)
	}
	c.Set(contentSafetyPipelineKey, &attachedHookPipeline{pipeline: NewPipeline(), vault: v})
	const event = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hello\"}\n\n"
	b.SetBytes(int64(len(event)))
	b.ReportAllocs()
	for b.Loop() {
		got, err := RestoreAttachedSSEEvent(c, event)
		if err != nil || got != event {
			b.Fatalf("普通文本交付异常: %v", err)
		}
	}
}

func BenchmarkSafetyToolSnapshot(b *testing.B) {
	settings := benchSafetySettings()
	body := `{"path":"fixture.txt","content":"` + strings.Repeat("data ", 20480) + `"}`
	c := &RequestBinding{Ctx: b.Context()}
	hooks := NewContentSafetyPipeline(&config.ConfigManager{})
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		c.Set(contentSafetyPipelineKey, &attachedHookPipeline{
			pipeline: hooks, vault: sensitive.NewVault(), metadata: HookContext{safetySettings: &settings},
		})
		if err := FeedAttachedStreamToolArgumentsSnapshot(c, "tool.0", body, "write"); err != nil {
			b.Fatal(err)
		}
	}
}
