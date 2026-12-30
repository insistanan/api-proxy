package agentflow

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
)

func TestRelayPolicy_HistoryRequiresCurrentSettingsAndPersists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".config", "config.json")
	open := func() *config.ConfigManager {
		t.Helper()
		cfg, err := config.NewConfigManager(path)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := open()
	defer func() {
		if err := cfg.Close(); err != nil {
			t.Error(err)
		}
	}()
	previous := cfg.GetOfficialSkillsSettings().AgentFlow
	if previous.ShareHistory {
		t.Fatal("初次启动不应共享历史")
	}
	save := func(policy config.AgentFlowSkillSettings, field string, enabled bool, status int) config.AgentFlowSkillSettings {
		t.Helper()
		body, err := json.Marshal(map[string]any{"previous": policy, "field": field, "enabled": enabled})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		saveRelayPolicy(cfg).ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/agent-flows/relay-policy", bytes.NewReader(body)))
		if w.Code != status {
			t.Fatalf("状态码 %d，预期 %d：%s", w.Code, status, w.Body.String())
		}
		var result config.AgentFlowSkillSettings
		if status == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result != cfg.GetOfficialSkillsSettings().AgentFlow {
				t.Fatal("回填与生效值不一致")
			}
		}
		return result
	}
	current := save(previous, "shareHistory", true, http.StatusOK)
	if !current.ShareHistory || current.NaturalRelay || current.ShareImages {
		t.Fatal("历史授权与其他权限未隔离")
	}
	save(previous, "shareImages", true, http.StatusConflict)
	if err := cfg.Close(); err != nil {
		t.Fatal(err)
	}
	cfg = open()
	if current != cfg.GetOfficialSkillsSettings().AgentFlow {
		t.Fatal("重启后历史策略不一致")
	}
	current = save(current, "shareImages", true, http.StatusOK)
	current = save(current, "shareHistory", false, http.StatusOK)
	if !current.ShareImages || current.ShareHistory {
		t.Fatal("关闭历史影响了图片设置")
	}
}
