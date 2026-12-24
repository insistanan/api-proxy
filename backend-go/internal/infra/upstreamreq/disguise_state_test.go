package upstreamreq

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestDisguiseStore_SnapshotIsolationAndContextBinding(t *testing.T) {
	store := NewDisguiseStore()
	store.SetSettings("3.1.0", "0.200.0", "2.0.0", "3.0.0", true)
	if err := store.SetCustomIdentityPatterns([]string{`(?i)^You are CustomBot\.`}); err != nil {
		t.Fatalf("设置自定义身份正则失败: %v", err)
	}
	const promptV2 = "<identity>\nYou are Antigravity, custom Google Deepmind prompt v2.\n</identity>"
	if err := store.SetAntigravityIdentity("2.0.0", "release", promptV2); err != nil {
		t.Fatalf("设置 Antigravity 身份段失败: %v", err)
	}

	firstSnap := store.Snapshot()
	if got := firstSnap.VersionsSnapshot(); got.EffectiveClaude != "3.1.0" || got.EffectiveCodex != "0.200.0" || got.EffectiveAntigravity != "2.0.0" || got.EffectiveOpenCode != "3.0.0" {
		t.Fatalf("首次快照版本不匹配: %+v", got)
	}
	if status := firstSnap.AntigravityIdentityStatus(); status.Version != "2.0.0" || status.Source != "release" {
		t.Fatalf("首次快照身份段状态不匹配: %+v", status)
	}

	// 更新 store 发布新快照后，之前捕获的不可变快照内容不能被改变。
	store.SetSettings("4.0.0", "0.300.0", "2.1.0", "4.0.0", false)
	if got := firstSnap.VersionsSnapshot(); got.EffectiveClaude != "3.1.0" || got.EffectiveAntigravity != "2.0.0" {
		t.Fatalf("旧快照不应被后续更新污染: %+v", got)
	}
	if got := store.Snapshot().VersionsSnapshot(); got.EffectiveClaude != "4.0.0" || got.EffectiveAntigravity != "2.1.0" {
		t.Fatalf("新快照未生效: %+v", got)
	}

	// 绑定到上下文的快照应主导 ApplyDisguisedIdentity 的头与正文版本。
	ctx := WithDisguiseSnapshot(context.Background(), firstSnap)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.com/v1/messages", http.NoBody)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	updated, err := ApplyDisguisedIdentity(req, []byte(`{"system":"You are CustomBot. Keep working.","messages":[]}`), IdentityKindAntigravity, BodyFormatMessages, true)
	if err != nil {
		t.Fatalf("应用 Antigravity 伪装失败: %v", err)
	}
	if ua := req.Header.Get("User-Agent"); !strings.Contains(ua, "antigravity/cli/2.0.0") {
		t.Fatalf("请求头未使用上下文绑定的快照版本: %s", ua)
	}
	if !strings.Contains(string(updated), "custom Google Deepmind prompt v2.") || strings.Contains(string(updated), "CustomBot") {
		t.Fatalf("请求体未使用上下文绑定的身份段与正则: %s", string(updated))
	}
}
