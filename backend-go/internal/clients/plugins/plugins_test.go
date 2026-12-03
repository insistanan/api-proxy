package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func TestActionJSON_FailedOutcomeIsNotSuccess(t *testing.T) {
	for _, raw := range []string{`{"outcome":"failed","message":"not found"}`, `{"success":false}`, `{"error":"denied"}`, `null`} {
		if _, err := parseActionJSON(json.RawMessage(raw)); err == nil {
			t.Fatalf("错误结果被标记成功: %s", raw)
		}
	}
	if _, err := parseActionJSON(json.RawMessage(`{"outcome":"ok"}`)); err != nil {
		t.Fatal(err)
	}
}

func TestCodexDistribution_ProtectsOnlyBundledPlugins(t *testing.T) {
	for _, tc := range []struct {
		id, distribution string
		bundled          bool
	}{
		{"computer-use@openai-bundled", "bundled", true},
		{"documents@openai-primary-runtime", "runtime", false},
		{"computer-use@community", "", false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			_, market := nativeEntryIdentity(gjson.Result{}, tc.id)
			entry := Entry{ID: tc.id, Marketplace: market, Manageable: true, Installable: true, Removable: true, Updateable: true}
			applyNativeDistribution("codex", &entry)
			if entry.Distribution != tc.distribution || entry.Installable == tc.bundled {
				t.Fatalf("插件来源或安装策略有误: %+v", entry)
			}
			for _, operation := range []string{"toggle", "remove", "update"} {
				err := checkNativeInstalledAction([]Entry{entry}, tc.id, operation)
				wantBlocked := tc.bundled && operation != "toggle"
				if (err != nil) != wantBlocked {
					t.Fatalf("%s 的操作权限有误: %v", operation, err)
				}
			}
		})
	}
}

func TestNativeActionMessage_ReportsUpdateWithoutRawJSON(t *testing.T) {
	if got := nativeActionMessage("update", `{"updateOutcome":"up_to_date","newVersion":"1.2.3","debug":"native log"}`); got != "已是最新版本（1.2.3）。" {
		t.Fatalf("更新结果有误: %s", got)
	}
	if got := nativeActionMessage("remove", `{"success":true,"pluginPath":"local/detail"}`); got != "操作完成，在新会话中生效。" {
		t.Fatalf("移除结果有误: %s", got)
	}
}

func TestToggleCodex_PreservesProviderAndRejectsStaleRevision(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	path := filepath.Join(root, "config.toml")
	raw := []byte("# 用户注释\nmodel = 'gpt-test'\n[model_providers.team]\nbase_url = 'https://example.test/v1'\n[plugins.\"demo@team\"]\nenabled = false\n")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	action := Action{ID: "demo@team", Enabled: true, Revision: filetxn.Revision(raw)}
	if _, err := toggleCodex(action); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := toml.Unmarshal(actual, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["model"] != "gpt-test" || parsed["plugins"].(map[string]any)["demo@team"].(map[string]any)["enabled"] != true {
		t.Fatalf("补丁改变了无关配置或未生效: %s", actual)
	}
	if _, err := toggleCodex(action); !errors.Is(err, filetxn.ErrConflict) {
		t.Fatalf("旧修订未被拒绝: %v", err)
	}
}

func TestTogglePi_RestoresOriginalResourceFilters(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", root)
	path := filepath.Join(root, "settings.json")
	raw := []byte(`{"custom":"保留","packages":[{"source":"npm:demo@1.0.0","skills":["a"],"extensions":["b"]}]}`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	service := New(nil)
	if _, err := service.Execute(context.Background(), Action{Agent: "pi", Operation: "toggle", ID: "npm:demo@1.0.0", Revision: filetxn.Revision(raw), Enabled: false}); err != nil {
		t.Fatal(err)
	}
	disabled, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(context.Background(), Action{Agent: "pi", Operation: "toggle", ID: "npm:demo@1.0.0", Revision: filetxn.Revision(disabled), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	value := gjson.ParseBytes(actual)
	if value.Get("custom").String() != "保留" || value.Get("packages.0.skills.0").String() != "a" || value.Get("packages.0.extensions.0").String() != "b" || value.Get("packages.0.themes").Exists() || value.Get("packages.0.apiProxyFilters").Exists() {
		t.Fatalf("原过滤未恢复: %s", actual)
	}
}

func TestDSHBundleProtection_ProtectsManagementContribution(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "bundle.yml"), []byte("- id: custom\n  group: true\n  config:\n    - id: manager\n      name: '@deepseek-ai/dsh-plugin-manager'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pkg := gjson.Parse(`{"dsh":{"bundle":{"patch":"bundle.yml"}}}`)
	protected, err := dshBundleProtection(root, pkg)
	if err != nil || !protected {
		t.Fatalf("第三方组合包的管理能力未被保护: %v %v", protected, err)
	}
}

func TestDSHGitTarget_PinsCommitAndRejectsTraversal(t *testing.T) {
	commit := "1234567890123456789012345678901234567890"
	target, err := dshGitTarget("https://github.com/team/plugins", commit, "packages/foo")
	if err != nil || target != "git+https://github.com/team/plugins.git#"+commit+"&path:/packages/foo" {
		t.Fatalf("精确来源错误: %s %v", target, err)
	}
	if _, err := dshGitTarget("https://github.com/team/plugins", commit, "../foo"); err == nil {
		t.Fatal("路径穿越未被拒绝")
	}
}
